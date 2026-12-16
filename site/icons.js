import { copyFile, mkdir, rename, writeFile } from "node:fs/promises";
import { randomUUID } from "node:crypto";
import { join } from "node:path";

export const fixtureIcons = join(import.meta.dirname, "fixtures/icons");
const localCache = join(import.meta.dirname, "node_modules/.cache/icons");

// Pages are already rendered, so unreachable alternatives and archived results
// never enter the download queue.
export async function copyIcons(
  pages,
  output,
  { iconSource, cache = localCache, fetchIcon = fetch } = {},
) {
  const names = new Set();
  for (const html of pages.values())
    for (const match of html.matchAll(/ data-i="([^"]*)"/g)) names.add(match[1]);
  const ready = new Set();
  let fetched = 0;
  const dir = join(output, "icons");
  if (names.size) await mkdir(dir, { recursive: true });
  if (!iconSource && names.size) await mkdir(cache, { recursive: true });
  const queue = names.values();
  async function worker() {
    for (const name of queue) {
      if (!/^[a-z0-9_-]+$/.test(name)) continue;
      const file = name + ".jpg";
      const src = join(iconSource ?? cache, file);
      const dest = join(dir, file);
      try {
        await copyFile(src, dest);
        ready.add(name);
        continue;
      } catch (error) {
        if (error.code !== "ENOENT") throw error;
      }
      if (iconSource) continue;
      for (let attempt = 0; attempt < 2; attempt++) {
        let data;
        try {
          const response = await fetchIcon(
            "https://wow.zamimg.com/images/wow/icons/medium/" + file,
            { signal: AbortSignal.timeout(3500) },
          );
          if (!response.ok) throw new Error("Icon unavailable");
          data = Buffer.from(await response.arrayBuffer());
          if (data[0] !== 255 || data[1] !== 216) throw new Error("Invalid JPEG");
        } catch {
          continue;
        }
        const tmp = src + "." + randomUUID();
        await writeFile(tmp, data);
        await rename(tmp, src);
        await copyFile(src, dest);
        fetched++;
        ready.add(name);
        break;
      }
    }
  }
  await Promise.all(Array.from({ length: 6 }, worker));
  let placeholders = 0;
  for (const [route, html] of pages)
    pages.set(
      route,
      html.replace(/ data-i="([^"]*)"/g, (_, name) => {
        // Ready names have passed the filename allowlist and are safe unquoted.
        if (ready.has(name)) return ` data-i=${name}`;
        placeholders++;
        return "";
      }),
    );
  console.log(
    `Item icons: ${fetched} fetched, ${[...names].filter((name) => name && !ready.has(name)).length} missing names, ${placeholders} placeholders, ${ready.size} used`,
  );
}
