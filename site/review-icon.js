import { foreverTooltip } from "./reviewed-icons.js";

// Review-time input only. Related items linked inside set tooltips are not identity evidence.
export function reviewIcon(item, pin, tooltipUrl, response, jpeg) {
  const markers = [...(response.tooltip ?? "").matchAll(/<!--i\?(\d+):[^>]*-->/g)];
  if (
    !Number.isSafeInteger(item.id) ||
    item.id <= 0 ||
    !item.name ||
    !item.quality ||
    !/^[0-9a-f]{40}$/.test(pin) ||
    tooltipUrl !== foreverTooltip(item.id) ||
    !markers.length ||
    !response.tooltip.trimEnd().endsWith(markers.at(-1)[0]) ||
    markers.some((m) => Number(m[1]) !== item.id) ||
    [response.id, response.itemId, response.item_id].some(
      (id) => id !== undefined && id !== item.id,
    ) ||
    response.name !== item.name ||
    ["poor", "common", "uncommon", "rare", "epic", "legendary", "artifact", "heirloom"][
      response.quality
    ] !== item.quality ||
    !/^[a-z0-9_-]+$/.test(response.icon ?? "") ||
    jpeg[0] !== 255 ||
    jpeg[1] !== 216
  )
    return null;
  return {
    id: item.id,
    returnedId: Number(markers.at(-1)[1]),
    name: item.name,
    quality: item.quality,
    icon: response.icon,
    tooltipUrl,
    pins: [pin],
  };
}
