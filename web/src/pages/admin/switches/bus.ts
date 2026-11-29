// A tiny announcement: the switches page tells the bar of every admin page what it has just read, so the bar shows a change the moment the page knows it, without a second request.
// It holds nothing: a listener that is not there when the page publishes simply misses it, and asks the platform on its own timer.
import type { SwitchesView } from '../../../api/adminTypesSwitches.ts'

type Listener = (view: SwitchesView) => void
const listeners = new Set<Listener>()

export function publishSwitches(view: SwitchesView): void {
  for (const l of [...listeners]) l(view)
}

export function subscribeSwitches(listener: Listener): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}
