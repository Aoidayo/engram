import { beforeEach, describe, expect, it } from 'vitest';
import {
  storedRoamDragArea,
  storedRoamAnimationPreset,
  storedRoamSwipePercent,
  storedRoamTilt,
  setRoamDragArea,
  setRoamAnimationPreset,
  setRoamSwipePercent,
  setRoamTilt,
} from '../lib/roam-preferences';

beforeEach(() => {
  const values = new Map<string, string>();
  Object.defineProperty(window, 'localStorage', {
    configurable: true,
    value: {
      getItem: (key: string) => values.get(key) ?? null,
      setItem: (key: string, value: string) => values.set(key, value),
      removeItem: (key: string) => values.delete(key),
      clear: () => values.clear(),
    },
  });
});

describe('roam preferences', () => {
  it('uses the documented swipe and tilt defaults', () => {
    expect(storedRoamDragArea()).toBe('edge');
    expect(storedRoamAnimationPreset()).toBe('fan');
    expect(storedRoamSwipePercent()).toBe(40);
    expect(storedRoamTilt()).toBe(0);
  });

  it('round-trips the drag area, swipe distance and tilt through local storage', () => {
    setRoamDragArea('all');
    setRoamAnimationPreset('zoom');
    setRoamSwipePercent(20);
    setRoamTilt(4);
    expect(storedRoamDragArea()).toBe('all');
    expect(storedRoamAnimationPreset()).toBe('zoom');
    expect(storedRoamSwipePercent()).toBe(20);
    expect(storedRoamTilt()).toBe(4);
  });

  it('maps the legacy whole-card preference to the three-side all mode', () => {
    window.localStorage.setItem('engram-roam-drag-area', 'card');
    expect(storedRoamDragArea()).toBe('all');
  });
});
