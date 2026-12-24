// Streaming text renderer shared by live thinking and live reply blocks: each
// newly appended slice becomes its own span with a fade-in, while old chunks
// merge into a static span once the list grows so long streams keep a small DOM.
import { useEffect, useRef, useState, type CSSProperties } from 'react'

interface StreamChunk { id: number; text: string; animate: boolean }

export default function StreamingText({ text, className, style }: {
  text: string
  className?: string
  style?: CSSProperties
}) {
  const [chunks, setChunks] = useState<StreamChunk[]>(() => [{ id: 0, text, animate: text.length > 0 }])
  const prevRef = useRef(text)
  const nextIdRef = useRef(1)
  useEffect(() => {
    const prev = prevRef.current
    prevRef.current = text
    if (text === prev) return
    if (text.startsWith(prev)) {
      const added = text.slice(prev.length)
      if (!added) return
      setChunks(prevChunks => {
        const next = [...prevChunks, { id: nextIdRef.current++, text: added, animate: true }]
        if (next.length > 80) {
          const cut = next.length - 50
          const merged: StreamChunk = {
            id: nextIdRef.current++,
            text: next.slice(0, cut).map(c => c.text).join(''),
            animate: false,
          }
          return [merged, ...next.slice(cut)]
        }
        return next
      })
    } else {
      setChunks([{ id: nextIdRef.current++, text, animate: text.length > 0 }])
    }
  }, [text])
  return (
    <div className={className} aria-live="polite" style={style}>
      {chunks.map(chunk => (
        <span key={chunk.id} className={chunk.animate ? 'stream-text-chunk' : undefined}>{chunk.text}</span>
      ))}
    </div>
  )
}
