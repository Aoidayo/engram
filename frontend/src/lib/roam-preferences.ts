/** Swipe distance as a percentage of the current card width. */
export const DEFAULT_ROAM_SWIPE_PERCENT = 40;
export const ROAM_SWIPE_PERCENTAGES = Array.from({ length: 13 }, (_, index) => 10 + index * 5);
/** Maximum paper tilt in degrees. Zero keeps the cards upright throughout a swipe. */
export const DEFAULT_ROAM_TILT = 0;
export const ROAM_TILT_DEGREES = Array.from({ length: 9 }, (_, index) => index);
const swipeKey = 'engram-roam-swipe-percent';
const tiltKey = 'engram-roam-tilt';
const sessionOverrides = new Map<string, number>();

function readPreference(key: string, options: number[], fallback: number): number {
  const sessionValue = sessionOverrides.get(key);
  if (sessionValue !== undefined) return sessionValue;
  try {
    const stored = window.localStorage.getItem(key);
    if (stored !== null && options.includes(Number(stored))) return Number(stored);
  } catch {
    // Storage may be unavailable in private mode or outside the browser.
  }
  return fallback;
}

function writePreference(key: string, options: number[], value: number): void {
  if (!options.includes(value)) return;
  try {
    window.localStorage.setItem(key, String(value));
    sessionOverrides.delete(key);
  } catch {
    // The choice still applies in this session if the browser cannot persist it.
    sessionOverrides.set(key, value);
  }
}

export function storedRoamSwipePercent(): number {
  return readPreference(swipeKey, ROAM_SWIPE_PERCENTAGES, DEFAULT_ROAM_SWIPE_PERCENT);
}

export function setRoamSwipePercent(value: number): void {
  writePreference(swipeKey, ROAM_SWIPE_PERCENTAGES, value);
}

export function storedRoamTilt(): number {
  return readPreference(tiltKey, ROAM_TILT_DEGREES, DEFAULT_ROAM_TILT);
}

export function setRoamTilt(value: number): void {
  writePreference(tiltKey, ROAM_TILT_DEGREES, value);
}
