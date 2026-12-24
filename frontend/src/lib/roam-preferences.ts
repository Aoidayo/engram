/** Swipe distance as a percentage of the current card width. */
export const DEFAULT_ROAM_SWIPE_PERCENT = 40;
export const ROAM_SWIPE_PERCENTAGES = Array.from({ length: 13 }, (_, index) => 10 + index * 5);
/** Maximum paper tilt in degrees. Zero keeps the cards upright throughout a swipe. */
export const DEFAULT_ROAM_TILT = 0;
export const ROAM_TILT_DEGREES = Array.from({ length: 9 }, (_, index) => index);
/** Visual transition preset used by roam drag, buttons and keyboard navigation. */
export type RoamAnimationPreset = 'fan' | 'slide' | 'zoom' | 'paper' | 'stack' | 'depth' | 'page' | 'none';
export const DEFAULT_ROAM_ANIMATION_PRESET: RoamAnimationPreset = 'fan';
export const ROAM_ANIMATION_PRESETS: readonly RoamAnimationPreset[] = ['fan', 'slide', 'zoom', 'paper', 'stack', 'depth', 'page', 'none'];
/** Where the mouse may start a roam page-turn drag. */
export type RoamDragArea = 'none' | 'edge' | 'all';
export const DEFAULT_ROAM_DRAG_AREA: RoamDragArea = 'edge';
export type RoamOrder = 'directory' | 'custom' | 'created' | 'random';
const roamOrders: readonly RoamOrder[] = ['directory', 'custom', 'created', 'random'];
export type RoamDirectoryMode = 'detailed' | 'compact';
const directoryModes: readonly RoamDirectoryMode[] = ['detailed', 'compact'];
const directoryModeKey = 'engram-roam-directory-mode';
const orderKey = 'engram-roam-order';
const swipeKey = 'engram-roam-swipe-percent';
const tiltKey = 'engram-roam-tilt';
const dragAreaKey = 'engram-roam-drag-area';
const animationPresetKey = 'engram-roam-animation';
const sessionOverrides = new Map<string, string | number>();

function readPreference<T extends number | string>(key: string, options: readonly T[], fallback: T): T {
  const sessionValue = sessionOverrides.get(key);
  if (sessionValue !== undefined && options.includes(sessionValue as T)) return sessionValue as T;
  try {
    const stored = window.localStorage.getItem(key);
    if (stored !== null) {
      const candidate = (typeof fallback === 'number' ? Number(stored) : stored) as T;
      if (options.includes(candidate)) return candidate;
    }
  } catch {
    // Storage may be unavailable in private mode or outside the browser.
  }
  return fallback;
}

function writePreference<T extends number | string>(key: string, options: readonly T[], value: T): void {
  if (!options.includes(value)) return;
  try {
    window.localStorage.setItem(key, String(value));
    sessionOverrides.delete(key);
  } catch {
    // The choice still applies in this session if the browser cannot persist it.
    sessionOverrides.set(key, value);
  }
}

export function storedRoamDirectoryMode(desktop: boolean): RoamDirectoryMode {
  return readPreference(directoryModeKey, directoryModes, desktop ? 'detailed' : 'compact');
}

export function setRoamDirectoryMode(mode: RoamDirectoryMode): void {
  writePreference(directoryModeKey, directoryModes, mode);
}

export function parseRoamOrder(value: string | undefined): RoamOrder | undefined {
  return roamOrders.find(order => order === value);
}

export function storedRoamOrder(): RoamOrder {
  return readPreference<RoamOrder>(orderKey, roamOrders, 'directory');
}

export function setRoamOrder(value: RoamOrder): void {
  writePreference(orderKey, roamOrders, value);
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

export function storedRoamDragArea(): RoamDragArea {
  // The earlier whole-card value keeps the user's global-drag intent, but now means the
  // three outer regions (header + side rails) rather than the selectable body.
  const value = readPreference<string>(dragAreaKey, ['none', 'edge', 'all', 'card'], DEFAULT_ROAM_DRAG_AREA);
  if (value === 'none') return 'none';
  return value === 'all' || value === 'card' ? 'all' : 'edge';
}

export function setRoamDragArea(value: RoamDragArea): void {
  writePreference(dragAreaKey, ['none', 'edge', 'all'], value);
}

export function storedRoamAnimationPreset(): RoamAnimationPreset {
  return readPreference<RoamAnimationPreset>(animationPresetKey, ROAM_ANIMATION_PRESETS, DEFAULT_ROAM_ANIMATION_PRESET);
}

export function setRoamAnimationPreset(value: RoamAnimationPreset): void {
  writePreference(animationPresetKey, ROAM_ANIMATION_PRESETS, value);
}
