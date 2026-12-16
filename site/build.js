import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
  statSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { renderList } from "./gear.js";
import { escapeHtml, link, listNames, rows, shell, soon, specs } from "./html.js";
import { changes, methodology, provenance, rankings, warnings } from "./pages.js";

const site = import.meta.dirname;
const fixtures = join(site, "fixtures", "with-tanks");
const json = (path) => JSON.parse(readFileSync(path, "utf8"));
const threatNote =
  "<p class='note'><strong>Threat partly unverified</strong> · Some upstream threat values still await in-game checks.</p>";

export function build({
  results = join(site, "../results"),
  config = join(site, "../config"),
  output = join(site, "dist"),
  environment = process.env.VERCEL_ENV,
  fixture = false,
} = {}) {
  if (fixture && environment === "production")
    throw new Error("Fixture builds are disabled in production");
  // Missing repository inputs should fail even when there is no published run.
  statSync(results);
  const published = existsSync(join(results, "run.json"));
  const sample = fixture || (!published && environment === "preview");
  const root = sample ? fixtures : results;
  const run = sample || published ? json(join(root, "run.json")) : null;
  const profilePage =
    run &&
    methodology(run, {
      fight: json(join(config, "fight_profiles.json")),
      buff: json(join(config, "buff_profiles.json")),
    });
  let bytes = 0;
  rmSync(output, { recursive: true, force: true });
  mkdirSync(output, { recursive: true });
  function copy(src, name) {
    const dest = join(output, name);
    mkdirSync(dirname(dest), { recursive: true });
    copyFileSync(src, dest);
    bytes += statSync(dest).size;
  }
  function read(name) {
    copy(join(root, name), `results/${name}`);
    return json(join(root, name));
  }
  function page(route, title, content, pin) {
    const html = shell({ title, content, run, sample, pin });
    const dir = join(output, route);
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, "index.html"), html);
    bytes += Buffer.byteLength(html);
  }
  copy(join(site, "style.css"), "style.css");
  if (!run) {
    const mod = readFileSync(join(site, "../go.mod"), "utf8");
    const pin = mod.match(
      /^\s*github\.com\/wowsims\/forever\s+\S+\s+\/\/\s+([a-f0-9]{40})\s*$/m,
    )?.[1];
    if (!pin) throw new Error("Missing upstream pin in go.mod");
    page("", "No results published yet", "", pin);
  } else {
    copy(join(root, "run.json"), "results/run.json");
    copy(join(site, "filter.js"), "filter.js");
    page("", "Tier list", rankings(read("tierlist.json"), run));
    page("changes", "Changes", changes(read("changes.json")));
    page("methodology", "Methodology", profilePage);
    const notices = read("warnings.json");
    for (const [id, spec] of Object.entries(run.specs)) {
      const [name] = specs[id];
      const path = `specs/${id}`;
      const base = read(`${path}/base.json`);
      const sourceRun = run.source_runs?.[id];
      const source = sourceRun ? `<p>Results from run ${escapeHtml(sourceRun)}</p>` : "";
      const lists = Object.entries(spec.lists);
      if (spec.role === "tank") {
        const nav = rows(
          lists,
          ([list, status]) =>
            `<li>${link(`/${path}/${list}/`, listNames[list])}${status === "pending" ? " · Coming soon" : ""}</li>`,
        );
        page(
          path,
          name,
          source +
            (spec.status === "pending" ? soon : "") +
            `<ul class="directory">${nav}</ul>` +
            threatNote +
            provenance(base, run.upstream_commit) +
            warnings(id, notices),
        );
      }
      for (const [list, status] of lists) {
        const tank = spec.role === "tank";
        const result = status === "pending" ? null : read(`${path}/${list}.json`);
        const callout = warnings(id, notices, list, result?.best);
        const content = result
          ? renderList(result, list, {
              pin: run.upstream_commit,
              profile: json(join(config, "scenarios", `${id}.json`)).fight_profile,
              warnings: callout,
            })
          : soon + callout;
        const note = provenance(base, run.upstream_commit, result);
        const back = tank ? `<p>${link(`/${path}/`, name)}</p>` : "";
        page(
          tank ? `${path}/${list}` : path,
          tank ? `${name} · ${listNames[list]}` : name,
          back + source + (tank ? threatNote : "") + content + note,
        );
      }
    }
  }
  console.log(`Static deploy size: ${bytes.toLocaleString("en-US")} bytes`);
  return bytes;
}
if (import.meta.main) build({ fixture: process.argv.includes("--fixture") });
