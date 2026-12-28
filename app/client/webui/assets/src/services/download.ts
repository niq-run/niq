// Trigger a browser download for an in-memory blob. The object URL is revoked
// on a short delay so the browser has time to start the download before the
// URL disappears.
export function downloadBlob(filename: string, blob: Blob, revokeDelayMs = 1000): void {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.style.display = 'none'
  document.body.append(link)
  link.click()
  link.remove()
  if (revokeDelayMs > 0) {
    window.setTimeout(() => URL.revokeObjectURL(url), revokeDelayMs)
  } else {
    URL.revokeObjectURL(url)
  }
}
