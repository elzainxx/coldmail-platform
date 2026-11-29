// The pure half of support/enrolment.ts: the shapes the proofs of the administrator's enrolment compare (a code that is nobody's, the form the platform shows a code in, a refusal as a structure). It imports
// nothing from Playwright and nothing of the stack, so that vitest loads it (enrolment-forms.test.ts) and holds it to what the platform does (internal/enrolcode).
//
// NOTHING HERE PRINTS A CODE. A refusal is a structure of the platform's fixed words, never the text of a request.
import { randomBytes } from 'node:crypto'

/** 32 lower-case hexadecimal characters that are nobody's code: 128 random bits (the chance that it is a live code is the chance of guessing one). Never printed. */
export const randomCode = (): string => randomBytes(16).toString('hex')

/** The form the platform shows a code in (internal/enrolcode Format): upper case, eight groups of four set off by hyphens. The platform and the screen ignore the case and the groups when it is typed back. */
export function shownForm(code: string): string {
  return (code.toUpperCase().match(/.{1,4}/g) ?? []).join('-')
}

/** A refusal as a spec compares it: the status, the platform's code word, its fixed sentence and its details (never the request id: it is different every time, by design). */
export interface Refusal {
  status: number
  code: string
  message: string
  details: unknown
}

/** What a refusal needs of an answer: its status and its body as JSON (Playwright's APIResponse has both). */
export interface Answer {
  status(): number
  json(): Promise<unknown>
}

export async function refusalOf(res: Answer): Promise<Refusal> {
  let envelope: { error?: { code?: unknown; message?: unknown; details?: unknown } } = {}
  try {
    envelope = (await res.json()) as typeof envelope
  } catch {
    // not JSON: the status and the empty members say enough
  }
  const e = envelope?.error ?? {}
  return { status: res.status(), code: typeof e.code === 'string' ? e.code : '', message: typeof e.message === 'string' ? e.message : '', details: e.details ?? null }
}
