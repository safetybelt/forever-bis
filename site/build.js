import {
  copyFileSync,
  readdirSync,
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
  statSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { copyIcons, fixtureIcons } from "./icons.js";
import { renderWithReviewedIcons } from "./reviewed-icons.js";
import { itemLink } from "./items.js";
import { renderList } from "./gear.js";
import {
  buildPath,
  buildRowId,
  listPath,
  escapeHtml,
  heading,
  link,
  listNames,
  rows,
  shell,
  soon,
  specLink,
  specs,
} from "./html.js";
import {
  changes,
  mainTrees,
  methodology,
  provenance,
  rankings,
  recordedProfile,
  warnings,
} from "./pages.js";

const site = import.meta.dirname;
const fixtures = join(site, "fixtures", "with-tanks");
const json = (path) => JSON.parse(readFileSync(path, "utf8"));
const threatNote =
  "<p class='note'><strong>Threat partly unverified</strong> · Some upstream threat values still await in-game checks.</p>";

export async function build({
  results = join(site, "../results"),
  config = join(site, "../config"),
  output = join(site, "dist"),
  environment = process.env.VERCEL_ENV,
  fixture = false,
  iconSource = fixture ? fixtureIcons : undefined,
  fetchIcon,
  iconReviews,
} = {}) {
  if (fixture && environment === "production")
    throw new Error("Fixture builds are disabled in production");
  // Missing repository inputs should fail even when there is no published run.
  statSync(results);
  const published = existsSync(join(results, "run.json"));
  const sample = fixture || (!published && environment === "preview");
  const root = sample ? fixtures : results;
  const run = sample || published ? json(join(root, "run.json")) : null;
  const historyPath = join(config, "profile_history.json");
  const profiles = run && {
    fight: json(join(config, "fight_profiles.json")),
    buff: json(join(config, "buff_profiles.json")),
    history: existsSync(historyPath) ? json(historyPath) : {},
  };
  const profilePage = run && methodology(run, profiles);
  let bytes = 0;
  rmSync(output, { recursive: true, force: true });
  mkdirSync(output, { recursive: true });
  function copy(src, name) {
    const dest = join(output, name);
    mkdirSync(dirname(dest), { recursive: true });
    copyFileSync(src, dest);
    bytes += statSync(dest).size;
  }
  function read(name, compact = false) {
    const data = json(join(root, name));
    if (compact) {
      const dest = join(output, "results", name);
      mkdirSync(dirname(dest), { recursive: true });
      const content = JSON.stringify(data);
      writeFileSync(dest, content);
      bytes += Buffer.byteLength(content);
    } else {
      copy(join(root, name), `results/${name}`);
    }
    return data;
  }
  const pages = new Map();
  function page(route, title, content, pin, hasHero = false) {
    const id = route.split("/")[1];
    pages.set(
      route,
      shell({ title, content, run, sample, pin, color: specs[id]?.[1], route, hasHero }),
    );
  }
  function writePage(route, html) {
    const dir = join(output, route);
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, "index.html"), html);
    bytes += Buffer.byteLength(html);
  }
  copy(join(site, "style.css"), "style.css");
  const controls = ["weapon-selection.cjs", "filter.js"]
    .map((name) => readFileSync(join(site, name), "utf8"))
    .join("\n");
  writeFileSync(join(output, "filter.js"), controls);
  bytes += Buffer.byteLength(controls);
  if (!run) {
    const mod = readFileSync(join(site, "../go.mod"), "utf8");
    const pin = mod.match(
      /^\s*github\.com\/wowsims\/forever\s+\S+\s+\/\/\s+([a-f0-9]{40})\s*$/m,
    )?.[1];
    if (!pin) throw new Error("Missing upstream pin in go.mod");
    page("", "No results published yet", "", pin);
  } else {
    renderWithReviewedIcons(run.upstream_commit, renderPublished, iconReviews);
  }
  function renderPublished() {
    copy(join(root, "run.json"), "results/run.json");
    const tiers = read("tierlist.json");
    const boundaries = json(join(config, "tierlist.json"));
    const dpsFight = recordedProfile(run, profiles, "fight", "raid");
    const canonicalSeconds = tiers.dps.duration_seconds ?? dpsFight.duration_seconds;
    if (!Number.isFinite(canonicalSeconds) || canonicalSeconds <= 0)
      throw new Error(`Canonical DPS duration must be positive: ${canonicalSeconds}s`);
    // Each build's main talent tree picks its card icon for scenarios in tree_icons.
    const trees = mainTrees(
      Object.fromEntries(
        Object.keys(run.specs)
          .map((id) => [id, join(root, "specs", id, "dps.json")])
          .filter(([, path]) => existsSync(path))
          .map(([id, path]) => [id, json(path)]),
      ),
    );
    const archive = join("runs", run.run_id);
    const optionsName = join(archive, "provisional-options.json");
    const provisional = existsSync(join(root, optionsName)) ? json(join(root, optionsName)) : null;
    if (provisional)
      copy(join(root, archive, "audit.json"), join("results", archive, "audit.json"));
    const comparisonLinks = new Map();
    page("changes", "Changes", changes(read("changes.json")));
    const longTrinkets = new Map();
    let hasCooldownRule = false;
    let hasLegacyLists = false;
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
            warnings(notices.known_issues[id]),
        );
      }
      for (const [list, status] of lists) {
        const tank = spec.role === "tank";
        const result =
          status === "pending" ? null : read(`${path}/${list}.json`, Boolean(provisional));
        const title = tank ? `${name} · ${listNames[list]}` : name;
        const route = tank ? `${path}/${list}` : path;
        let profile;
        if (result) {
          const current = json(join(config, "scenarios", `${id}.json`)).fight_profile;
          const recorded = recordedProfile(
            run,
            profiles,
            "fight",
            Object.hasOwn(run.fight_profile_versions, current) ? current : "raid",
          );
          profile = `${recorded.duration_seconds} ± ${recorded.variation_seconds} seconds · ${recorded.version}`;
        }
        function listPage(route, view, pageTitle) {
          if (view && provisional) {
            view = { ...view, audit_panels: provisional[id + "/" + view.build] ?? {} };
          }
          if (view) {
            if (Object.hasOwn(view, "long_cooldown_alternatives")) hasCooldownRule = true;
            else hasLegacyLists = true;
          }
          for (const row of Object.values(view?.long_cooldown_alternatives ?? {}).flat()) {
            for (const item of [row.item, ...(row.item.identical ?? [])])
              longTrinkets.set(item.id, item);
          }
          const issues = notices.known_issues[id];
          const content = view
            ? renderList(view, list, {
                heading: heading(title, run),
                pin: run.upstream_commit,
                published: result,
                profile,
                issues,
              })
            : soon + warnings(issues);
          page(
            route,
            pageTitle,
            content +
              (tank ? `<p>${specLink(id)}</p>` : "") +
              source +
              (tank ? threatNote : "") +
              provenance(base, run.upstream_commit, view),
            undefined,
            Boolean(view),
          );
        }
        listPage(route, result, title);
        for (const build of result?.talent_comparison ?? []) {
          if (build.id === result.build) continue;
          const path = buildPath(result, list, build);
          if (!path) {
            comparisonLinks.set(listPath(id, list, build.id), `/${route}/#${buildRowId(build.id)}`);
            continue;
          }
          const view = {
            ...build,
            spec: id,
            race: result.race,
            build: build.id,
            page_notes: result.page_notes,
            talent_comparison: result.talent_comparison,
          };
          listPage(path.slice(1, -1), view, `${title} · ${build.name}`);
        }
      }
    }
    page(
      "",
      "Tier list",
      rankings(tiers, run, boundaries, tiers.dps, dpsFight, trees, comparisonLinks),
    );
    pages.set(`duration/${canonicalSeconds}`, pages.get(""));
    for (const view of tiers.fixed_dps ?? []) {
      page(
        "duration/" + view.duration_seconds,
        "Tier list",
        rankings(tiers, run, boundaries, view, dpsFight, trees, comparisonLinks),
      );
    }
    const minutes =
      json(join(config, "settings.json")).long_cooldown_trinkets.min_cooldown_seconds / 60;
    let cooldownPolicy =
      "These results predate the long-cooldown rule and can recommend such trinkets as BiS.";
    if (hasCooldownRule) {
      cooldownPolicy = hasLegacyLists
        ? "Lists produced with the long-cooldown rule measure these trinkets as alternatives and exclude them from BiS. Older lists in these results can still recommend them as BiS."
        : "These lists measure such trinkets as alternatives and exclude them from BiS.";
    }
    page(
      "methodology",
      "Methodology",
      profilePage +
        (provisional
          ? `<p>${link("/results/runs/" + run.run_id + "/audit.json", "Original search audit")}</p>`
          : "") +
        `<h2 id="long-cooldown-trinkets">Long-cooldown trinkets</h2><p>The simulator can use a trinket on every pull. A trinket with an on-use cooldown of ${minutes} minutes or more cannot be used every fight. ${cooldownPolicy}</p>` +
        (longTrinkets.size
          ? "<ul>" +
            rows(
              [...longTrinkets.values()].sort((a, b) => a.name.localeCompare(b.name)),
              (item) => `<li>${itemLink(item)}</li>`,
            ) +
            "</ul>"
          : ""),
    );
  }
  await copyIcons(pages, output, { iconSource, fetchIcon });
  // Omit optional HTML table end tags where the following tag closes the cell or row.
  for (const [route, html] of pages)
    writePage(
      route,
      html
        .replace(/<\/(?:td|th)>(?=\s*<(?:td\b|th\b|\/tr>))/g, "")
        .replace(/<\/p><\/li>(?=\s*<(?:li\b|\/ul>))/g, "")
        .replace(/<\/tr>(?=\s*<(?:tr\b|\/tbody>|\/thead>))/g, "")
        .replace(/\n\s*</g, "<"),
    );
  if (existsSync(join(output, "icons")))
    for (const file of readdirSync(join(output, "icons")))
      bytes += statSync(join(output, "icons", file)).size;
  console.log(`Static deploy size: ${bytes.toLocaleString("en-US")} bytes`);
  return bytes;
}
if (import.meta.main) {
  const args = process.argv.slice(2);
  const index = args.indexOf("--icon-source");
  if (index !== -1 && !args[index + 1]) throw new Error("--icon-source requires a directory");
  await build({
    fixture: args.includes("--fixture"),
    iconSource: index === -1 ? undefined : args[index + 1],
  });
}
