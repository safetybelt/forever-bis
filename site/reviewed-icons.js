import { AsyncLocalStorage } from "node:async_hooks";
import entries from "./reviewed-icons.json" with { type: "json" };

// Bind the review index to one render, including concurrent builds of older releases.
const release = new AsyncLocalStorage();
export const foreverTooltip = (id) =>
  `https://nether.wowhead.com/tooltip/item/${id}?dataEnv=16&locale=0`;
export function renderWithReviewedIcons(pin, render, reviews = entries) {
  const byId = new Map();
  if (/^[0-9a-f]{40}$/.test(pin)) {
    for (const entry of reviews) {
      if (!entry.pins?.includes(pin)) continue;
      const verified =
        entry.returnedId === entry.id && entry.tooltipUrl === foreverTooltip(entry.id);
      byId.set(entry.id, verified && !byId.has(entry.id) ? entry : null);
    }
  }
  return release.run(byId, render);
}

export function displayIcon(item) {
  if (item.icon !== "") return item.icon;
  const entry = release.getStore()?.get(item.id);
  return entry &&
    item.name &&
    item.quality &&
    entry.name === item.name &&
    entry.quality === item.quality
    ? entry.icon
    : "";
}
