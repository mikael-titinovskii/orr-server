// The key colour palette. Colours are stored by name — the database and the API
// carry "blue", never CSS — and each name maps to a theme token declared in
// index.css, so swatches are the only place the colour is spelled out.

import type { KeyInfo } from "../api/types";

export const KEY_COLORS = [
  "blue",
  "teal",
  "green",
  "amber",
  "red",
  "pink",
  "purple",
  "gray",
] as const;

export type KeyColor = (typeof KEY_COLORS)[number];

/** The swatch classes, one static class per colour so Tailwind emits them. */
export const KEY_DOT: Record<KeyColor, string> = {
  blue: "bg-key-blue",
  teal: "bg-key-teal",
  green: "bg-key-green",
  amber: "bg-key-amber",
  red: "bg-key-red",
  pink: "bg-key-pink",
  purple: "bg-key-purple",
  gray: "bg-key-gray",
};

/** The colour a key shows until someone picks one. A small string hash makes the
 *  default stable across browsers and reloads, so a key nobody has coloured
 *  still reads as the same colour everywhere. */
export function defaultKeyColor(id: string): KeyColor {
  let hash = 0;
  for (let i = 0; i < id.length; i++) {
    hash = (hash * 31 + id.charCodeAt(i)) >>> 0;
  }
  return KEY_COLORS[hash % KEY_COLORS.length];
}

/** The key's chosen colour, or its default when none was stored or the stored
 *  name is not one this build renders. */
export function keyColor(key: KeyInfo): KeyColor {
  return (KEY_COLORS as readonly string[]).includes(key.color)
    ? (key.color as KeyColor)
    : defaultKeyColor(key.id);
}
