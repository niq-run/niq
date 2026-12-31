import { useCallback, useEffect, useRef, useState } from 'react'
import { useI18n } from '../i18n'
import { getContentText, oneLine } from '../components/talk/talk-utils'
import type { ApprovalEntry, EventPayload, ViewMode } from '../types'
import { getProjectStorage, removeProjectStorage, setProjectStorage, useProjectScope } from '../services/projectStorage'
import {
  isNotificationTone,
  playNotificationChime,
  unlockNotificationSound,
  type NotificationTone,
} from '../services/notificationSound'

// Where the opt-in is remembered across reloads.
// Kept under its original key so an existing opt-in survives the rename.
const NOTIFY_KEY = 'niq-approval-notify'
// Sound preference and chosen tone for notifications, per project. Sound
// defaults to on so the chime plays until the reader turns it off.
const NOTIFY_SOUND_KEY = 'niq-approval-notify-sound'
const NOTIFY_TONE_KEY = 'niq-approval-notify-tone'

// The browser's answer to "may this page show notifications?".
// 'unsupported' covers both a missing Notification API and a page served
// outside a secure context (the API exists there but never grants).
export type NotifyPermission = 'granted' | 'denied' | 'default' | 'unsupported'

function readPermission(): NotifyPermission {
  if (typeof window === 'undefined' || typeof Notification === 'undefined') return 'unsupported'
  if (!window.isSecureContext) return 'unsupported'
  return Notification.permission as NotifyPermission
}

function readOptIn(project?: string): boolean {
  return getProjectStorage(NOTIFY_KEY, project) === '1'
}

function readSound(project?: string): boolean {
  return getProjectStorage(NOTIFY_SOUND_KEY, project) !== '0'
}

function readTone(project?: string): NotificationTone {
  const value = getProjectStorage(NOTIFY_TONE_KEY, project)
  return isNotificationTone(value) ? value : 'chime'
}

// Browser notifications: approval requests and finished turns. The sidebar's
// switch is one opt-in for all of them.
//
// The Notification API only exists in a secure context and needs an explicit
// permission grant, which browsers accept only from inside a user gesture —
// so the opt-in is a bell in the sidebar footer and this hook is the plumbing
// around it.
//
// The set of already-announced requests is per scope (the project the
// approvals belong to): switching projects must not announce the other
// project's backlog.
export function useApprovalNotifications(scope: string, view: ViewMode, onNavigate: () => void, onNotify?: () => void) {
  const { t } = useI18n()
  const projectScope = useProjectScope()
  const [permission, setPermission] = useState<NotifyPermission>(() => readPermission())
  const [on, setOn] = useState(() => readOptIn(projectScope))
  const [sound, setSoundState] = useState(() => readSound(projectScope))
  const [tone, setToneState] = useState<NotificationTone>(() => readTone(projectScope))

  useEffect(() => {
    setOn(readOptIn(projectScope))
    setSoundState(readSound(projectScope))
    setToneState(readTone(projectScope))
  }, [projectScope])

  // The values the notify path reads, kept in refs so the announce callback
  // stays stable and the poll that calls it is never restarted.
  const tRef = useRef(t)
  tRef.current = t
  const onRef = useRef(on)
  onRef.current = on
  const soundRef = useRef(sound)
  soundRef.current = sound
  const toneRef = useRef(tone)
  toneRef.current = tone
  const permRef = useRef(permission)
  permRef.current = permission
  const viewRef = useRef(view)
  viewRef.current = view
  const navRef = useRef(onNavigate)
  navRef.current = onNavigate
  const notifyRef = useRef(onNotify)
  notifyRef.current = onNotify

  // The approval ids already announced, and the scope they belong to.
  // null until the first list arrives: that first list is the backlog
  // predating this page being open, so it is seeded silently rather than
  // announced.
  const seenRef = useRef<{ scope: string; ids: Set<string> } | null>(null)

  // Turning the feature on asks the browser for permission. The request must
  // run inside the click handler, so it is issued synchronously here — the
  // promise only resolves the outcome.
  const setSound = useCallback((next: boolean) => {
    if (next) {
      unlockNotificationSound()
      playNotificationChime(toneRef.current, true)
    }
    setSoundState(next)
    setProjectStorage(NOTIFY_SOUND_KEY, next ? '1' : '0', projectScope)
  }, [projectScope])

  // Picking a tone previews it right away — the click is also the user gesture
  // that lets the page start audio.
  const setTone = useCallback((next: NotificationTone) => {
    unlockNotificationSound()
    setToneState(next)
    setProjectStorage(NOTIFY_TONE_KEY, next, projectScope)
    playNotificationChime(next, true)
  }, [projectScope])

  const unlock = useCallback(() => {
    unlockNotificationSound()
  }, [])

  const toggle = useCallback(() => {
    // Re-read: the user may have allowed (or blocked) notifications in the
    // browser's settings since the page loaded.
    const perm = readPermission()
    setPermission(perm)
    if (perm === 'granted') {
      const next = !onRef.current
      setOn(next)
      if (next) {
        unlock()
        setProjectStorage(NOTIFY_KEY, '1', projectScope)
      } else {
        removeProjectStorage(NOTIFY_KEY, projectScope)
      }
      return
    }
    if (perm !== 'default') return
    Notification.requestPermission().then(p => {
      setPermission(p as NotifyPermission)
      if (p !== 'granted') return
      unlock()
      setOn(true)
      setProjectStorage(NOTIFY_KEY, '1', projectScope)
    }).catch(() => { /* the prompt was dismissed */ })
  }, [projectScope, unlock])

  // Browsers only let a page start audio after a user gesture. After a reload
  // the opt-in and sound switch are already on, so catch the first pointer or
  // key press to unlock the chime before a notification needs it.
  useEffect(() => {
    if (!on || !sound) return
    let unlocked = false
    const onGesture = () => {
      if (unlocked) return
      unlocked = true
      window.removeEventListener('pointerdown', onGesture, true)
      window.removeEventListener('keydown', onGesture, true)
      unlockNotificationSound()
    }
    window.addEventListener('pointerdown', onGesture, true)
    window.addEventListener('keydown', onGesture, true)
    return () => {
      window.removeEventListener('pointerdown', onGesture, true)
      window.removeEventListener('keydown', onGesture, true)
    }
  }, [on, sound])

  // The permission can change outside the page (the site's own setting in the
  // browser, or a policy update). Re-reading it when the tab comes back means
  // the switch stops saying "blocked" the moment it is no longer true.
  useEffect(() => {
    const onFocus = () => setPermission(readPermission())
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [])

  // Called with every freshly polled list. Announces the requests that are
  // new since the last call.
  const announce = useCallback((list: ApprovalEntry[]) => {
    const seen = seenRef.current
    // A first list, or another project's: its backlog is not news — it is
    // seeded silently so only what arrives afterwards is announced.
    if (!seen || seen.scope !== scope) {
      seenRef.current = { scope, ids: new Set(list.map(a => a.id)) }
      return
    }
    const fresh = list.filter(a => !a.decision && !seen.ids.has(a.id))
    for (const a of list) seen.ids.add(a.id)
    if (fresh.length === 0) return
    if (!onRef.current || permRef.current !== 'granted') return
    // The user is looking straight at the list: no notification needed.
    if (viewRef.current === 'approvals' && document.hasFocus()) return
    for (const a of fresh) {
      const worker = (a.worker_id ?? '').trim()
      const title = worker
        ? tRef.current('approvals.notify.workerTitle', { worker })
        : tRef.current('approvals.notify.title')
      showNotification(title, approvalBody(a), a.id, () => navRef.current(), soundRef.current, toneRef.current, notifyRef.current)
    }
  }, [scope])

  // A turn's terminal reply (a response that dispatched no tool calls) is the
  // point where a long request is "done": announce it with the same opt-in as
  // approvals. onOpen is supplied by the caller because the click should land
  // on the worker that answered, not on the approvals list.
  //
  // A short id ring dedupes: a reconnect can replay the latest events, and the
  // same answer must not buzz twice.
  const announcedRef = useRef<string[]>([])
  const announceResponse = useCallback((evt: EventPayload, onOpen: () => void) => {
    if (!onRef.current || permRef.current !== 'granted') return
    // A stream can replay events the page never saw (a reconnect, a resumed
    // cursor). Only an answer that just happened is news; anything stamped
    // well in the past is history being re-delivered.
    const at = Number(evt.timestamp)
    if (Number.isFinite(at) && Date.now() - at > 120_000) return
    if (announcedRef.current.includes(evt.id)) return
    announcedRef.current.push(evt.id)
    if (announcedRef.current.length > 200) announcedRef.current.shift()
    const snippet = oneLine(getContentText(evt), 80)
    const worker = (evt.worker_id ?? '').trim()
    const title = worker
      ? tRef.current('talk.notify.workerTitle', { worker })
      : tRef.current('talk.notify.title')
    showNotification(title, snippet, 'response-' + evt.id, () => {
      window.focus()
      onOpen()
    }, soundRef.current, toneRef.current, notifyRef.current)
  }, [])

  return { permission, on, toggle, sound, setSound, tone, setTone, announce, announceResponse }
}

// The notification body: who set the request in motion (when that differs from
// the requesting worker already named in the title) and the directory it wants
// mounted — the actionable part, without the envelope's bookkeeping.
function approvalBody(a: ApprovalEntry): string {
  const origin = typeof a.payload?.origin === 'string' && a.payload.origin !== '' ? a.payload.origin : a.worker_id
  const actor = origin !== a.worker_id ? origin : ''
  return [actor, a.path].filter(Boolean).join(' \u00b7 ')
}

// Show one notification. Returns false when the browser refused — the API
// is unavailable outside a secure context, and some browsers only allow it
// from a service worker, in which case the constructor throws.
function showNotification(title: string, body: string, tag: string, onClick: () => void, sound = true, tone: NotificationTone = 'chime', onNotify?: () => void): boolean {
  if (typeof Notification === 'undefined') return false
  if (Notification.permission !== 'granted') return false
  try {
    // The notification itself stays silent: browser/OS notification sounds are
    // not controllable and follow the system alert volume, which can be zero
    // while normal audio plays. The sound switch drives our own Web Audio chime
    // instead — one implementation for both the browser and the desktop shell.
    const options: NotificationOptions = {
      body,
      tag: 'niq-approval-' + tag,
      silent: true,
    }
    const n = new Notification(title, options)
    if (sound) playNotificationChime(tone)
    // A notification marks the moment the sidebar's worker states are most
    // likely stale (a turn finished, or a worker is waiting on input). Let the
    // caller refresh them now instead of continuously fast-polling while busy.
    onNotify?.()
    n.onclick = () => {
      // Bring the tab forward, then jump to the approvals list.
      window.focus()
      onClick()
      n.close()
    }
    return true
  } catch {
    return false
  }
}
