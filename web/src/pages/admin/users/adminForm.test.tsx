// The result line every admin change keeps on screen (ActionResult): in the page from the start so a screen reader announces what is put in it, out of sight (and out of the layout)
// while it is empty, and a tinted sentence once an action worked. The paired control of each claim is the other state.
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ActionResult } from './adminForm.tsx'

describe('ActionResult', () => {
  it('is a live region that is out of sight while nothing was done, and the same region as a valid-tinted sentence once something was', () => {
    const { rerender } = render(<ActionResult runner={{ failure: null, done: null }} />)
    const idle = screen.getByRole('status')
    expect(idle).toHaveAttribute('aria-live', 'polite')
    expect(idle).toBeEmptyDOMElement()
    expect(idle).toHaveClass('sr-only') // no dead space in a form that has not been used yet

    rerender(<ActionResult runner={{ failure: null, done: 'Granted 10 credits.' }} />)
    const done = screen.getByRole('status')
    expect(done).toBe(idle) // the same element, so the text that appears in it is announced
    expect(done).toHaveTextContent('Granted 10 credits.')
    expect(done).not.toHaveClass('sr-only')
    expect(done).toHaveClass('bg-status-valid-bg', 'text-status-valid') // a sentence in words, in the valid family
  })

  it('shows a failure as an alert of its own and keeps the status region (control: hidden when the failure belongs to a field)', () => {
    const failure = { text: 'That did not work.', reference: null, code: 'conflict', field: undefined }
    const { rerender } = render(<ActionResult runner={{ failure, done: null }} />)
    expect(screen.getByRole('alert')).toHaveTextContent('That did not work.')
    expect(screen.getByRole('status')).toBeInTheDocument()

    rerender(<ActionResult runner={{ failure, done: null }} hideFailure />)
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })
})
