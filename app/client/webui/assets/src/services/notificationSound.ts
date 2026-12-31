// The notification chime, synthesized with Web Audio.
//
// The Notification API has no custom sound: whether the browser plays one is
// left to the OS / browser notification settings. On macOS that sound goes
// through the alert channel, whose volume is separate from the output volume
// and may be zero while other audio plays. So notifications are posted silent
// and the page plays this chime at the normal output volume instead. The same
// code runs in a browser and in the desktop shell, so every platform gets the
// same selectable tones.
//
// In the desktop shell the tone is rendered offline and played natively
// instead: WKWebView's Web Audio session can stop audibly outputting while
// its graphs still report "running" (after sleep or an audio-route change),
// and a fresh AudioContext does not reset that session. The native path does
// not depend on it; browsers keep using the realtime Web Audio path below.

import { isDesktopShell, playDesktopNotificationSound } from './desktop'

export type NotificationTone =
  | 'chime'
  | 'glass'
  | 'marimba'
  | 'dingdong'
  | 'rise'
  | 'pop'
  | 'soft'
  | 'kalimba'
  | 'chord'
  | 'basso'
  | 'deep'
  | 'digital'
  | 'pulse'
  | 'signal'
  | 'synth'

export const NOTIFICATION_TONES: readonly NotificationTone[] = [
  'chime', 'glass', 'marimba', 'dingdong', 'rise', 'pop',
  'soft', 'kalimba', 'chord', 'basso', 'deep',
  'digital', 'pulse', 'signal', 'synth',
]

/** The picker groups tones the way system sound lists usually do: bright
 *  alerts first, then the low / mellow ones, then the purely synthetic set. */
export const NOTIFICATION_TONE_GROUPS: readonly { key: 'bright' | 'calm' | 'electronic'; tones: readonly NotificationTone[] }[] = [
  { key: 'bright', tones: ['chime', 'glass', 'marimba', 'dingdong', 'rise', 'pop'] },
  { key: 'calm', tones: ['soft', 'kalimba', 'chord', 'basso', 'deep'] },
  { key: 'electronic', tones: ['digital', 'pulse', 'signal', 'synth'] },
]

export function isNotificationTone(value: string | null | undefined): value is NotificationTone {
  return !!value && (NOTIFICATION_TONES as readonly string[]).includes(value)
}

interface ToneNote {
  /** Seconds after the chime starts. */
  at: number
  /** Starting frequency in Hz. */
  freq: number
  /** Optional ending frequency for a pitch glide. */
  toFreq?: number
  dur: number
  wave: 'sine' | 'triangle' | 'square' | 'sawtooth'
  gain: number
  /** Fade-in time in seconds; the default is a short percussive attack. */
  attack?: number
  /** Optional filter in the note's chain; `toFreq` sweeps it over the note. */
  filter?: { type: 'lowpass' | 'bandpass' | 'highpass'; freq: number; toFreq?: number; q?: number }
  /** Pitch vibrato: `depth` in cents, `rate` in Hz. */
  vibrato?: { rate: number; depth: number }
  /** Amplitude tremolo: `depth` 0..1 (1 reaches silence between pulses). */
  tremolo?: { rate: number; depth: number }
}

const TONES: Record<NotificationTone, ToneNote[]> = {
  // Two rising notes — the default.
  chime: [
    { at: 0, freq: 880, dur: 0.18, wave: 'sine', gain: 0.3 },
    { at: 0.14, freq: 1174.66, dur: 0.34, wave: 'sine', gain: 0.3 },
  ],
  // A bright crystalline ping with two short partials, in the spirit of the
  // macOS Glass / Crystal alert sound.
  glass: [
    { at: 0, freq: 1567.98, dur: 0.65, wave: 'sine', gain: 0.22 },
    { at: 0, freq: 3135.96, dur: 0.35, wave: 'sine', gain: 0.06 },
    { at: 0, freq: 4703.94, dur: 0.18, wave: 'sine', gain: 0.025 },
  ],
  // The classic iOS Tri-tone / "Marimba 1-5-8": three quick wooden notes on
  // D-A-D (root, fifth, octave). The 3.93x partial is the mallet's short
  // knock, which is what separates a marimba from a plain sine beep.
  marimba: [
    { at: 0, freq: 587.33, dur: 0.45, wave: 'sine', gain: 0.26 },
    { at: 0, freq: 2308.2, dur: 0.06, wave: 'sine', gain: 0.04 },
    { at: 0.075, freq: 880.0, dur: 0.45, wave: 'sine', gain: 0.25 },
    { at: 0.075, freq: 3458.4, dur: 0.06, wave: 'sine', gain: 0.04 },
    { at: 0.15, freq: 1174.66, dur: 0.75, wave: 'sine', gain: 0.24 },
    { at: 0.15, freq: 4616.4, dur: 0.08, wave: 'sine', gain: 0.035 },
  ],
  // Two falling bell notes, a doorbell "ding-dong" (E6 -> C6). Bell voice:
  // a fundamental with a quieter 2x partial that dies early and a faint 3x
  // sparkle on top.
  dingdong: [
    { at: 0, freq: 1318.51, dur: 0.7, wave: 'sine', gain: 0.22 },
    { at: 0, freq: 2650.2, dur: 0.32, wave: 'sine', gain: 0.048 },
    { at: 0, freq: 3982.0, dur: 0.18, wave: 'sine', gain: 0.015 },
    { at: 0.15, freq: 1046.5, dur: 1.0, wave: 'sine', gain: 0.22 },
    { at: 0.15, freq: 2103.5, dur: 0.45, wave: 'sine', gain: 0.048 },
    { at: 0.15, freq: 3160.4, dur: 0.25, wave: 'sine', gain: 0.015 },
  ],
  // Two rising bell notes up a fifth (C6 -> G6), the "rise" shape many
  // messenger alerts use for a finished task.
  rise: [
    { at: 0, freq: 1046.5, dur: 0.55, wave: 'sine', gain: 0.22 },
    { at: 0, freq: 2103.5, dur: 0.25, wave: 'sine', gain: 0.048 },
    { at: 0, freq: 3160.4, dur: 0.14, wave: 'sine', gain: 0.015 },
    { at: 0.12, freq: 1567.98, dur: 0.9, wave: 'sine', gain: 0.22 },
    { at: 0.12, freq: 3151.6, dur: 0.4, wave: 'sine', gain: 0.048 },
    { at: 0.12, freq: 4735.3, dur: 0.23, wave: 'sine', gain: 0.015 },
  ],
  // A quick rising bubble pop.
  pop: [
    { at: 0, freq: 480, toFreq: 860, dur: 0.09, wave: 'sine', gain: 0.3 },
    { at: 0.07, freq: 1200, toFreq: 900, dur: 0.14, wave: 'sine', gain: 0.15 },
  ],
  // Two warm, low-mid notes (E4 -> G4) with a slow swell and a faint octave
  // shimmer — a gentle kalimba/harp touch rather than a bright chime.
  soft: [
    { at: 0, freq: 329.63, dur: 0.6, wave: 'sine', gain: 0.22, attack: 0.05 },
    { at: 0, freq: 659.25, dur: 0.3, wave: 'sine', gain: 0.035, attack: 0.05 },
    { at: 0.18, freq: 392.0, dur: 0.8, wave: 'sine', gain: 0.19, attack: 0.05 },
    { at: 0.18, freq: 784.0, dur: 0.4, wave: 'sine', gain: 0.03, attack: 0.05 },
  ],
  // A two-note kalimba pluck up a fifth (G5 -> D6): warm body with a tiny
  // high tine tick (the 5.95x partial) and a soft octave.
  kalimba: [
    { at: 0, freq: 783.99, dur: 0.6, wave: 'sine', gain: 0.24 },
    { at: 0, freq: 4664.7, dur: 0.06, wave: 'sine', gain: 0.028 },
    { at: 0, freq: 1567.98, dur: 0.3, wave: 'sine', gain: 0.012 },
    { at: 0.11, freq: 1174.66, dur: 0.9, wave: 'sine', gain: 0.22 },
    { at: 0.11, freq: 6989.2, dur: 0.09, wave: 'sine', gain: 0.022 },
    { at: 0.11, freq: 2349.3, dur: 0.45, wave: 'sine', gain: 0.011 },
  ],
  // Three softly rolled notes of a neutral C chord (C5-E5-G5), like a
  // thumb piano chord; a faint octave partial warms up the top.
  chord: [
    { at: 0, freq: 523.25, dur: 0.9, wave: 'sine', gain: 0.16 },
    { at: 0, freq: 1046.5, dur: 0.3, wave: 'sine', gain: 0.02 },
    { at: 0.045, freq: 659.25, dur: 0.95, wave: 'sine', gain: 0.15 },
    { at: 0.045, freq: 1318.51, dur: 0.3, wave: 'sine', gain: 0.018 },
    { at: 0.09, freq: 783.99, dur: 1.1, wave: 'sine', gain: 0.14 },
    { at: 0.09, freq: 1567.98, dur: 0.35, wave: 'sine', gain: 0.016 },
  ],
  // A warm low two-note figure (D3 -> G3) with a soft octave partial so it
  // still reads on small laptop speakers, like the macOS Basso / Mezzo alert.
  basso: [
    { at: 0, freq: 146.83, dur: 0.55, wave: 'sine', gain: 0.32 },
    { at: 0, freq: 293.66, dur: 0.35, wave: 'sine', gain: 0.08 },
    { at: 0.14, freq: 196.0, dur: 0.75, wave: 'sine', gain: 0.28 },
    { at: 0.14, freq: 392.0, dur: 0.45, wave: 'sine', gain: 0.06 },
  ],
  // A low, slowly decaying temple bell.
  deep: [
    { at: 0, freq: 220, dur: 1.6, wave: 'sine', gain: 0.3 },
    { at: 0, freq: 440, dur: 1.1, wave: 'sine', gain: 0.08 },
    { at: 0, freq: 660, dur: 0.7, wave: 'sine', gain: 0.035 },
    { at: 0, freq: 880, dur: 0.4, wave: 'sine', gain: 0.02 },
  ],
  // ── Electronic: waveforms, filters and modulation instead of acoustic
  // partials. Each one has a distinct synthetic gesture (square chirp, pulsing
  // buzz, resonant sweep, low hum) rather than borrowing a real instrument. ──
  // A retro chiptune two-beep (E6 -> G6): square wave dominant, tamed by a
  // low-pass, with a tiny sine octave on top.
  digital: [
    { at: 0, freq: 1318.51, dur: 0.08, wave: 'square', gain: 0.07, filter: { type: 'lowpass', freq: 3200, q: 0.7 } },
    { at: 0, freq: 2637.02, dur: 0.05, wave: 'sine', gain: 0.03 },
    { at: 0.1, freq: 1567.98, dur: 0.14, wave: 'square', gain: 0.065, filter: { type: 'lowpass', freq: 3400, q: 0.7 } },
    { at: 0.1, freq: 3135.96, dur: 0.08, wave: 'sine', gain: 0.025 },
  ],
  // Three quick filtered buzz pulses — a communicator / power-up rhythm
  // (A4, A4, then E5 on the last, longer pulse).
  pulse: [
    { at: 0, freq: 440, dur: 0.055, wave: 'sawtooth', gain: 0.09, filter: { type: 'lowpass', freq: 1800, q: 3 } },
    { at: 0, freq: 440, dur: 0.055, wave: 'square', gain: 0.04, filter: { type: 'lowpass', freq: 1800, q: 3 } },
    { at: 0.085, freq: 440, dur: 0.055, wave: 'sawtooth', gain: 0.09, filter: { type: 'lowpass', freq: 1800, q: 3 } },
    { at: 0.085, freq: 440, dur: 0.055, wave: 'square', gain: 0.04, filter: { type: 'lowpass', freq: 1800, q: 3 } },
    { at: 0.17, freq: 659.25, dur: 0.16, wave: 'sawtooth', gain: 0.09, filter: { type: 'lowpass', freq: 2000, q: 3 } },
    { at: 0.17, freq: 659.25, dur: 0.16, wave: 'square', gain: 0.035, filter: { type: 'lowpass', freq: 2000, q: 3 } },
  ],
  // An uplink-style synth ping with two echoes: a short triangle/saw blip on
  // B5 with a sine sub, repeated slightly quieter and duller at +0.16s and
  // +0.30s. The repeats stay at a clear, audible level so the tail reads as
  // part of the signal, with the falling filter carrying the sense of distance.
  signal: [
    { at: 0, freq: 987.77, dur: 0.12, wave: 'triangle', gain: 0.15,
      filter: { type: 'lowpass', freq: 2600, q: 1.2 } },
    { at: 0, freq: 493.88, dur: 0.12, wave: 'sine', gain: 0.06 },
    { at: 0, freq: 987.77, dur: 0.12, wave: 'sawtooth', gain: 0.025,
      filter: { type: 'lowpass', freq: 2600, q: 1.2 } },
    { at: 0.16, freq: 987.77, dur: 0.14, wave: 'triangle', gain: 0.085,
      filter: { type: 'lowpass', freq: 2400, q: 1.2 } },
    { at: 0.16, freq: 493.88, dur: 0.14, wave: 'sine', gain: 0.035 },
    { at: 0.16, freq: 987.77, dur: 0.14, wave: 'sawtooth', gain: 0.014,
      filter: { type: 'lowpass', freq: 2400, q: 1.2 } },
    { at: 0.3, freq: 987.77, dur: 0.2, wave: 'triangle', gain: 0.05,
      filter: { type: 'lowpass', freq: 1800, q: 1.2 } },
    { at: 0.3, freq: 493.88, dur: 0.2, wave: 'sine', gain: 0.022 },
    { at: 0.3, freq: 987.77, dur: 0.2, wave: 'sawtooth', gain: 0.008,
      filter: { type: 'lowpass', freq: 1800, q: 1.2 } },
  ],
  // Two short buzzing "hm-hm" syllables inside ~0.7s: low sawtooth pairs a
  // few Hz apart (slow beating wobble), each pulsed by a fast 28 Hz amplitude
  // tremolo so they read as a rough motor/buzzer rather than a smooth note,
  // plus a small pitch flutter. The second syllable drops a tone and lasts a
  // little longer, keeping the duration in line with the other tones.
  synth: [
    { at: 0, freq: 110, dur: 0.28, wave: 'sawtooth', gain: 0.14, attack: 0.035,
      filter: { type: 'lowpass', freq: 900, q: 2 },
      vibrato: { rate: 6.5, depth: 12 }, tremolo: { rate: 28, depth: 0.8 } },
    { at: 0, freq: 113, dur: 0.28, wave: 'sawtooth', gain: 0.1, attack: 0.035,
      filter: { type: 'lowpass', freq: 800, q: 2 }, tremolo: { rate: 28, depth: 0.6 } },
    { at: 0, freq: 220, dur: 0.28, wave: 'triangle', gain: 0.06, attack: 0.035,
      filter: { type: 'lowpass', freq: 1100, q: 1 }, tremolo: { rate: 28, depth: 0.5 } },

    { at: 0.34, freq: 98, dur: 0.38, wave: 'sawtooth', gain: 0.14, attack: 0.045,
      filter: { type: 'lowpass', freq: 800, q: 2 },
      vibrato: { rate: 6, depth: 10 }, tremolo: { rate: 28, depth: 0.8 } },
    { at: 0.34, freq: 101, dur: 0.38, wave: 'sawtooth', gain: 0.1, attack: 0.045,
      filter: { type: 'lowpass', freq: 720, q: 2 }, tremolo: { rate: 28, depth: 0.6 } },
    { at: 0.34, freq: 196, dur: 0.38, wave: 'triangle', gain: 0.06, attack: 0.045,
      filter: { type: 'lowpass', freq: 1000, q: 1 }, tremolo: { rate: 28, depth: 0.5 } },
  ],
}

let context: AudioContext | null = null

function createAudioContext(): AudioContext | null {
  if (typeof window === 'undefined' || typeof window.AudioContext === 'undefined') return null
  try {
    return new AudioContext()
  } catch {
    return null
  }
}

function audioContext(): AudioContext | null {
  if (context && context.state === 'closed') context = null
  if (!context) context = createAudioContext()
  return context
}

// WebKit can leave an AudioContext stuck in a non-running state after an audio
// route change or an interrupted media session, and in the desktop WebView a
// plain reload can keep that stuck audio session for the same origin. Rebuild
// the context from a fresh one (closing the old one) when it will not run.
function freshAudioContext(): AudioContext | null {
  const old = context
  context = null
  if (old) {
    try {
      void old.close().catch(() => {})
    } catch { /* already closed */ }
  }
  return audioContext()
}

/**
 * Resume the audio context from a user gesture. Browsers only let a page start
 * audio after an interaction; the notification bell / sound switch are such
 * gestures, and the first pointer or key press after a reload is caught too so
 * a later chime is not blocked by the autoplay policy.
 */
export function unlockNotificationSound(): void {
  let ctx = audioContext()
  if (!ctx) return
  // WebKit's non-standard "interrupted" state can stick across resumes; a
  // fresh context created inside the gesture is the reliable reset.
  if ((ctx.state as string) === 'interrupted') ctx = freshAudioContext() ?? ctx
  if (ctx.state !== 'running') {
    void ctx.resume().catch(() => {})
  }
}

function scheduleChime(ctx: BaseAudioContext, tone: NotificationTone): void {
  const t0 = ctx.currentTime + 0.01
  for (const note of TONES[tone]) {
    const start = t0 + note.at
    const end = start + note.dur
    const osc = ctx.createOscillator()
    const gain = ctx.createGain()
    osc.type = note.wave
    osc.frequency.setValueAtTime(note.freq, start)
    if (note.toFreq) osc.frequency.exponentialRampToValueAtTime(note.toFreq, end)
    const attack = note.attack ?? 0.015
    gain.gain.setValueAtTime(0.0001, start)
    gain.gain.exponentialRampToValueAtTime(note.gain, start + attack)
    gain.gain.exponentialRampToValueAtTime(0.0001, end)
    osc.connect(gain)

    // Optional modulation / filter stages, all scheduled to live exactly as
    // long as the note so nothing keeps running after it finishes.
    if (note.vibrato) {
      const lfo = ctx.createOscillator()
      const depth = ctx.createGain()
      lfo.frequency.setValueAtTime(note.vibrato.rate, start)
      depth.gain.setValueAtTime(note.vibrato.depth, start)
      lfo.connect(depth)
      depth.connect(osc.detune)
      lfo.start(start)
      lfo.stop(end + 0.02)
    }
    let output: AudioNode = gain
    if (note.tremolo) {
      const trem = ctx.createGain()
      const lfo = ctx.createOscillator()
      const depth = ctx.createGain()
      const amount = Math.max(0, Math.min(1, note.tremolo.depth))
      trem.gain.setValueAtTime(1 - amount / 2, start)
      lfo.frequency.setValueAtTime(note.tremolo.rate, start)
      depth.gain.setValueAtTime(amount / 2, start)
      lfo.connect(depth)
      depth.connect(trem.gain)
      lfo.start(start)
      lfo.stop(end + 0.02)
      output.connect(trem)
      output = trem
    }
    if (note.filter) {
      const filter = ctx.createBiquadFilter()
      filter.type = note.filter.type
      filter.Q.setValueAtTime(note.filter.q ?? 1, start)
      filter.frequency.setValueAtTime(note.filter.freq, start)
      if (note.filter.toFreq) filter.frequency.exponentialRampToValueAtTime(note.filter.toFreq, end)
      output.connect(filter)
      output = filter
    }
    output.connect(ctx.destination)
    osc.start(start)
    osc.stop(end + 0.02)
  }
}

// ── Desktop native path ──
// Render the same tone schedule into an OfflineAudioContext (pure DSP, no
// audio device), encode it as a 16-bit mono WAV and let the shell play it.

function encodeWavMono(buffer: AudioBuffer): Uint8Array {
  const samples = buffer.getChannelData(0)
  const rate = Math.round(buffer.sampleRate)
  const dataLen = samples.length * 2
  const out = new Uint8Array(44 + dataLen)
  const view = new DataView(out.buffer)
  const writeStr = (off: number, text: string) => {
    for (let i = 0; i < text.length; i++) out[off + i] = text.charCodeAt(i)
  }
  writeStr(0, 'RIFF')
  view.setUint32(4, 36 + dataLen, true)
  writeStr(8, 'WAVE')
  writeStr(12, 'fmt ')
  view.setUint32(16, 16, true)
  view.setUint16(20, 1, true) // PCM
  view.setUint16(22, 1, true) // mono
  view.setUint32(24, rate, true)
  view.setUint32(28, rate * 2, true)
  view.setUint16(32, 2, true)
  view.setUint16(34, 16, true)
  writeStr(36, 'data')
  view.setUint32(40, dataLen, true)
  for (let i = 0; i < samples.length; i++) {
    const s = Math.max(-1, Math.min(1, samples[i]))
    view.setInt16(44 + i * 2, s < 0 ? Math.round(s * 0x8000) : Math.round(s * 0x7fff), true)
  }
  return out
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(binary)
}

const desktopToneWav = new Map<NotificationTone, Promise<string | null>>()

function renderToneWav(tone: NotificationTone): Promise<string | null> {
  const cached = desktopToneWav.get(tone)
  if (cached) return cached
  const pending = (async () => {
    if (typeof OfflineAudioContext === 'undefined') return null
    const notes = TONES[tone]
    const duration = notes.reduce((max, n) => Math.max(max, n.at + n.dur), 0) + 0.05
    const rate = 48000
    const offline = new OfflineAudioContext(1, Math.ceil(duration * rate), rate)
    scheduleChime(offline, tone)
    const buffer = await offline.startRendering()
    return bytesToBase64(encodeWavMono(buffer))
  })().catch(() => {
    desktopToneWav.delete(tone)
    return null
  })
  desktopToneWav.set(tone, pending)
  return pending
}

async function playDesktopChime(tone: NotificationTone): Promise<boolean> {
  const data = await renderToneWav(tone)
  if (!data) return false
  return playDesktopNotificationSound(data)
}

function playWebAudioChime(tone: NotificationTone, force: boolean): void {
  let ctx = audioContext()
  if (!ctx) return

  // An explicit click (picking a tone / turning sound on) creates a new context
  // inside the gesture when the existing one is not running: WebKit can leave a
  // context suspended/interrupted so resuming it stays silent, while a fresh
  // one created in the click works immediately.
  if (ctx.state !== 'running' && force) {
    ctx = freshAudioContext()
    if (!ctx) return
  }
  if (ctx.state === 'running') {
    scheduleChime(ctx, tone)
    return
  }

  const active = ctx
  // Resume, then schedule on the settled context (notes queue until it starts
  // running, matching the behaviour that worked before the state check was
  // added). If resume itself fails, rebuild the context and try once more.
  void active.resume().then(() => {
    scheduleChime(active, tone)
  }).catch(() => {
    const fresh = freshAudioContext()
    if (fresh) void fresh.resume().then(() => scheduleChime(fresh, tone)).catch(() => {})
  })
}

let lastChime = 0

/**
 * Play the selected tone. Several notifications arriving together share one
 * chime; `force` skips the throttle for an explicit preview (picking a tone).
 */
export function playNotificationChime(tone: NotificationTone = 'chime', force = false): void {
  const now = Date.now()
  if (!force && now - lastChime < 400) return
  lastChime = now

  // Desktop: prefer the shell's native player. If the command is missing
  // (older shell) or rendering fails, fall back to realtime Web Audio.
  if (isDesktopShell()) {
    void playDesktopChime(tone).then(ok => {
      if (!ok) playWebAudioChime(tone, force)
    })
    return
  }
  playWebAudioChime(tone, force)
}
