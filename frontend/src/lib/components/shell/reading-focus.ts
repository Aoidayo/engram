/** Reading views can hide shell navigation without remounting their contents. */
export const READING_FOCUS = Symbol('reading-focus');
export type ReadingFocusRoute = 'roam' | 'deck-qa';
export type SetReadingFocus = (route: ReadingFocusRoute, enabled: boolean) => void;
