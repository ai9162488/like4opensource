// USDCoin amounts are always shown with exactly 4 decimals.

/** fmtUSDC(12.48) → "12.4800"; fmtUSDC(1.284, true) → "+1.2840". */
export function fmtUSDC(n: number | null | undefined, signed = false): string {
  let v = typeof n === 'number' && isFinite(n) ? n : 0;
  // Avoid "-0.0000" for tiny negative rounding noise.
  if (Math.abs(v) < 0.00005) v = 0;
  const s = v.toFixed(4);
  return signed && v >= 0 ? '+' + s : s;
}

/** The currency label from the profile, USDCoin when the profile has none yet. */
export function currencyLabel(c: string | null | undefined): string {
  return c && c.trim() ? c.trim() : 'USDCoin';
}
