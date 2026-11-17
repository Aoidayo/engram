/** The roaming view can hide shell chrome without remounting its card. */
export const ROAM_FOCUS = Symbol('roam-focus');
export type SetRoamFocus = (enabled: boolean) => void;
