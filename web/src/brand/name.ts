// THE BRAND FILE, part 1: the words. The product name and its tagline are written here and nowhere else in web/ (the one place besides is
// the copy catalogue, which takes the name from this file: src/copy/common.ts, key common.brand). A gate (scripts/check-brand.sh) fails when the name
// is spelled in any other tracked file under web/, tests and the browser specs included: they read BRAND_NAME.
//
// This file is plain TypeScript with no import, so vite.config.ts can read it at build time (the static <title> of index.html takes the name from it).
// The mark is the other half of the brand file: Seal.tsx (the wax seal) and Wordmark.tsx (the seal beside the name).
//
// Names that are NOT the product name and stay as they are: the `coldmail-theme` key of the stored theme and the `__Host-coldmail_rt` cookie of the
// session are names of stored data (changing either would forget a theme and sign people out).

/** The working name of the product. It is not final until the owner's trademark and domain check. */
export const BRAND_NAME = 'Cachet'

/**
 * The tagline of the sign-in screens, in three pieces so that the middle one can be set in the serif italic and the light accent:
 * <span>{TAGLINE_BEFORE}</span><em>{TAGLINE_EMPHASIS}</em><span>{TAGLINE_AFTER}</span> reads "Every message, sealed with care."
 */
export const TAGLINE_BEFORE = 'Every message, '
export const TAGLINE_EMPHASIS = 'sealed'
export const TAGLINE_AFTER = ' with care.'

/** The line under the tagline. */
export const TAGLINE_ACCESS = 'By invitation.'
