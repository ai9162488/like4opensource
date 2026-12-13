// The daily job limit stepper (run settings and per-account limit): steps of
// 10 up to 500, one step above 500 is "no limit" (0), one step below "no
// limit" is 500 again.

export const CAP_STEP = 10;
export const CAP_MAX = 500;

/** The next value one step down (dir -1) or up (dir 1). */
export function nextCap(v: number, dir: -1 | 1): number {
  if (dir < 0) return v === 0 ? CAP_MAX : Math.max(CAP_STEP, Math.ceil(v / CAP_STEP) * CAP_STEP - CAP_STEP);
  return v >= CAP_MAX ? 0 : Math.floor(v / CAP_STEP) * CAP_STEP + CAP_STEP;
}

export function canCapDown(v: number): boolean {
  return v === 0 || v > CAP_STEP;
}

export function canCapUp(v: number): boolean {
  return v !== 0;
}

/** "60" or "no limit". */
export function capText(v: number): string {
  return v > 0 ? String(v) : 'no limit';
}
