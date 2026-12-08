// Colour scales ported verbatim from v1 (internal/app/tui.go, provider_quality.go).
// Each column is coloured against its own 10th/90th percentile bounds, so one
// outlier cannot flatten the scale, and a display-only contrast boost spreads the
// scores away from the worst endpoint.

/** Linear-interpolation percentile (matches v1 percentileFloat). */
export function percentile(values: number[], p: number): number {
  if (values.length === 0) return 0;
  const clamped = Math.max(0, Math.min(1, Number.isNaN(p) ? 0 : p));
  const position = clamped * (values.length - 1);
  const lower = Math.floor(position);
  const upper = Math.min(values.length - 1, lower + 1);
  const fraction = position - lower;
  return values[lower] + (values[upper] - values[lower]) * fraction;
}

/** 10th and 90th percentiles, the gradient endpoints. */
export function robustBounds(values: number[]): [number, number] {
  const sorted = [...values].sort((a, b) => a - b);
  return [percentile(sorted, 0.1), percentile(sorted, 0.9)];
}

/** Normalizes into [0,1]: best maps to 1, worst to 0, clamped. Degenerate -> 1. */
export function scoreFor(value: number, best: number, worst: number): number {
  if (best === worst) return 1;
  return Math.max(0, Math.min(1, (value - worst) / (best - worst)));
}

// v1 boosts scores with this exponent (0.35), which stretches the middle toward
// green so white shows only in a thin band. Set to 1 (no boost) so the middle of
// each column's P10-P90 range is white: the full diverging red -> white -> green
// is visible, with the peak blue still on the best 5%.
const DISPLAY_CONTRAST_EXPONENT = 1;

/** Display-only contrast boost; preserves [0,1] and both endpoints. */
export function displayContrastScore(score: number): number {
  if (score <= 0) return 0;
  if (score >= 1) return 1;
  return Math.pow(score, DISPLAY_CONTRAST_EXPONENT);
}

function hex(r: number, g: number, b: number): string {
  const part = (n: number) => Math.max(0, Math.min(255, Math.round(n))).toString(16).padStart(2, "0");
  return `#${part(r)}${part(g)}${part(b)}`;
}

/**
 * Red -> white -> green, with the best 5% (score >= 0.95) in the peak blue
 * (ANSI 81, #5fd7ff). Endpoint shades match ANSI 203 (#ff5f5f) and 42 (#00d700).
 */
export function gradientColor(score: number): string {
  if (score >= 0.95) return "#5fd7ff";
  if (score <= 0.5) {
    const t = score / 0.5;
    return hex(255, 95 + 160 * t, 95 + 160 * t); // #ff5f5f -> #ffffff
  }
  const t = (score - 0.5) / 0.5;
  return hex(255 * (1 - t), 255 - 40 * t, 255 * (1 - t)); // #ffffff -> #00d700
}

/** Error intensity: higher is worse. Pale #ffd7d7 -> strong #ff5f5f (ANSI 203). */
export function qualityErrorColor(score: number): string {
  if (score >= 1) return "#ff5f5f";
  const shade = 215 - Math.round(120 * Math.max(0, score));
  return hex(255, shade, shade);
}

/** Error score: worse (higher rate) maps to 1. */
export function errorRateScore(value: number, low: number, high: number): number {
  if (low === high) return 1;
  return scoreFor(value, high, low);
}
