// isValidWorkerId mirrors the control plane's validateWorkerID: the id becomes
// a bus identity and an event map key, so the only characters rejected are the
// ones that would make it unaddressable or ambiguous — whitespace, path
// separators, the '@' mention prefix and control characters. Everything else,
// non-ASCII included, is accepted.
export function isValidWorkerId(id: string): boolean {
  if (id === '' || id === '.' || id === '..') return false
  return !/[\s/\\@\u0000-\u001f\u007f-\u009f]/.test(id)
}
