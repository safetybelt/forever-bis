import { escapeHtml, number, rows, table, words } from "./html.js";
import {
  categories,
  itemName,
  restriction,
  source,
  usable,
  itemLink,
  enchant,
  statChanges,
} from "./items.js";
import weaponSelection from "./weapon-selection.cjs";
const { selectWeaponSetups, weaponRowsHtml } = weaponSelection;

const key = (hand) => `${hand.id}/${hand.suffix}`;
const panels = [
  ["Main hands", "main_hand", "pair"],
  ["Off hands", "off_hand", "pair"],
  ["Two-handers", "main_hand", "two_hand"],
];

function eligible(record, capture, list, constraints) {
  if (!record || !capture.contexts?.[record.context]) return false;
  const { comparison, metrics, constraints: c } = record;
  if (
    ![
      comparison?.delta,
      comparison?.error95,
      comparison?.candidate_mean,
      comparison?.reference_mean,
    ].every(Number.isFinite)
  )
    return false;
  if (list === "dps")
    return (
      comparison.paired_samples >= 2 &&
      metrics?.dps?.Samples >= comparison.paired_samples &&
      Number.isFinite(metrics.dps.Mean)
    );
  if (
    !constraints ||
    !c?.crit_immune ||
    c.tps_shortfall != null ||
    c.tmi_excess != null ||
    !Number.isFinite(metrics.chance_of_death) ||
    ![metrics.tps, metrics.tmi].every(
      (m) => m?.Samples > 0 && Number.isFinite(m.Mean) && Number.isFinite(m.Error95),
    )
  )
    return false;
  return list === "tank-threat"
    ? Number.isFinite(c.tmi_max) &&
        c.tmi_max === constraints.tmi_max &&
        c.tps_min == null &&
        Number.isFinite(c.tmi_margin_pct) &&
        c.tmi_margin_pct === constraints.tmi_margin_pct &&
        metrics.tmi.Mean <= c.tmi_max
    : Number.isFinite(c.tps_min) &&
        c.tps_min === constraints.tps_min &&
        c.tmi_max == null &&
        c.tps_rule &&
        c.tps_rule === constraints.tps_rule &&
        metrics.tps.Mean >= c.tps_min;
}

// A signature is scoped to this export's single reference. Normalize object key
// order and preserve signed zero, which JSON.stringify normally collapses.
function comparisonSignature(record, request) {
  const { metrics, comparison, context, main_hand, off_hand } = record;
  if (
    typeof metrics.met_precision !== "boolean" ||
    ![metrics.dps, metrics.tps].every(
      (m) =>
        Number.isFinite(m?.Error95) && Number.isFinite(m?.Mean) && Number.isInteger(m?.Samples),
    ) ||
    ![metrics.mana_left, metrics.mana_left_samples, metrics.seconds_oom].every(Number.isFinite)
  )
    return request;
  return JSON.stringify(
    [context, metrics, comparison, main_hand.enchant, off_hand.enchant],
    (_, value) => {
      if (Object.is(value, -0)) return "-0";
      if (value && typeof value === "object" && !Array.isArray(value)) {
        return Object.fromEntries(
          Object.keys(value)
            .sort()
            .map((key) => [key, value[key]]),
        );
      }
      return value;
    },
  );
}

// Captures identify enchants but do not publish their static vectors. Equal
// contributions cancel; an unmatched nonzero effect cannot be priced from its name.
function setupStatChanges(record, reference, metadata, weights) {
  const hands = (r) => [r.main_hand, r.off_hand];
  const effects = (r) =>
    hands(r)
      .map((h) => h.enchant)
      .sort((a, b) => a - b)
      .join("/");
  if (effects(record) !== effects(reference)) return "";
  function piece(hand, slot) {
    if (!hand.id) return { identity: key(hand), stats: {} };
    const meta = metadata.get(key(hand));
    if (!meta) return;
    const w = meta.weapon;
    if (w) {
      if (![w.speed, w.min_damage, w.max_damage].every(Number.isFinite) || w.speed <= 0) return;
    } else if (!["WeaponTypeShield", "WeaponTypeOffHand"].includes(meta.weapon_type)) return;
    return { ...meta, identity: key(hand), slot };
  }
  const pairs = [];
  for (const [slot, hand, other] of [
    ["ItemSlotMainHand", record.main_hand, reference.main_hand],
    ["ItemSlotOffHand", record.off_hand, reference.off_hand],
  ]) {
    if (key(hand) === key(other)) continue;
    const item = piece(hand, slot),
      ref = piece(other, slot);
    if (!item || !ref) return "";
    pairs.push([item, ref]);
  }
  // A weapon moved to the other hand keeps its additive stats, but its
  // speed and DPS still need comparing with the old occupant of each hand.
  const removed = pairs.map(([, ref]) => ref);
  const added = pairs
    .map(([item]) => item)
    .filter((item) => {
      const match = removed.findIndex((ref) => ref.identity === item.identity);
      if (match < 0) return true;
      removed.splice(match, 1);
      return false;
    });
  return statChanges(added, removed, weights, "dps", {}, pairs);
}

// Only labels come from ordinary gear. Scores, partners and effects come from one captured request.
export function measuredWeapons(
  result,
  list,
  metric,
  sourceCategories,
  { top, perSource, handAudits, published },
) {
  const c = result.weapon_partners;
  if (!c) return "";
  const provisional = result.audit_panels?.ItemSlotMainHand || result.audit_panels?.ItemSlotOffHand;
  function auditLookup() {
    const saved = [
      ...(result.audit_panels?.ItemSlotMainHand ?? []),
      ...(result.audit_panels?.ItemSlotOffHand ?? []),
    ];
    if (!saved.length) return "";
    const choices = new Map(),
      records = [];
    for (const entry of saved) {
      for (const focal of entry.hands) {
        const k = focal.slot + "/" + focal.id + "/" + (focal.random_suffix_id || 0);
        choices.set(k, words(focal.slot) + " · " + focal.name);
        const other = entry.hands.find((h) => h.slot !== focal.slot);
        const source = ["Any", "Alliance", "Horde"]
          .map((side) => {
            const cats = focal.sources
              .filter((s) => side === "Any" || !s.side || s.side === side)
              .map((s) => s.category);
            return `data-audit-${side.toLowerCase()}="${[...new Set(cats)].join(" ")}"`;
          })
          .join(" ");
        const label = (h) =>
          escapeHtml(h.name) +
          " #" +
          h.id +
          (h.random_suffix_id ? " · suffix " + h.random_suffix_id : "") +
          (h.enchant ? " · enchant #" + h.enchant : " · no enchant");
        records.push(
          `<tr hidden data-audited data-focal="${k}" data-audit-sides="Any ${entry.sides.join(" ")}" ${source}><td>${label(focal)}</td><td>${other ? label(other) : "Empty off hand"}</td><td>${entry.metric.Mean.toFixed(2)} ± ${entry.metric.Error95.toFixed(2)}</td><td>${entry.metric.Samples}</td><td><a href="#audit-${entry.index}">Original audit row</a></td></tr>`,
        );
      }
    }
    return `<section data-audit-block><h3>Audited weapon partners</h3><p>Choose either hand to see its exact measured setups on ${escapeHtml(words(result.race))}. Source filters apply to the selected hand.</p><label>Weapon <select data-audit-lookup><option value="">Choose a hand and weapon</option>${[
      ...choices,
    ]
      .sort((a, b) => a[1].localeCompare(b[1]))
      .map(([k, label]) => '<option value="' + k + '">' + escapeHtml(label) + "</option>")
      .join(
        "",
      )}</select></label>${table(["Selected hand", "Partner", "Mean DPS ± 95% error", "Samples", "Evidence"], records.join(""))}<p data-audit-empty>Choose a weapon to view the measured setups.</p></section>`;
  }
  const primary = list === "dps";
  const heading = '<h2 id="measured-weapons">Measured weapon setups</h2>';
  const ref = c.records?.[c.reference];
  function matchesEquipped(hand, slot) {
    const item = result.best.gear.find((i) => i.slot === slot);
    return (
      hand?.id === (item?.id || 0) &&
      hand.suffix === (item?.random_suffix_id || 0) &&
      hand.enchant === (item?.enchant || 0)
    );
  }
  if (
    c.version !== 1 ||
    c.mode !== "capture" ||
    c.scenario !== result.spec + "/" + result.build ||
    c.objective !== list ||
    (primary &&
      (!matchesEquipped(ref?.main_hand, "ItemSlotMainHand") ||
        !matchesEquipped(ref?.off_hand, "ItemSlotOffHand"))) ||
    !eligible(ref, c, list, result.best.constraints)
  )
    return primary
      ? weaponPanel(result, [], "", { top, perSource }, sourceCategories)
      : heading + "<p>No measurement for this setup.</p>";
  const metadata = new Map(),
    artwork = new Map(),
    enchants = new Map();
  // A captured hand can lack a display name in this build but appear as
  // ordinary gear in another build of the same publication.
  for (const build of new Set([published, ...published.talent_comparison, result])) {
    const alternatives = [
      ...Object.values(build.alternatives ?? {}).flat(),
      ...Object.values(build.long_cooldown_alternatives ?? {}).flat(),
      ...(build.restricted_alternatives ?? []).map((opt) => opt.best_without),
    ];
    const items = [
      ...(build.best?.gear ?? []),
      ...(build.other_race_bis?.best?.gear ?? []),
      ...alternatives.flatMap((row) => (row ? [row.item, row.paired_with] : [])),
    ];
    for (const item of items) {
      if (!item) continue;
      for (const i of [item, ...(item.identical ?? [])]) {
        const id = `${i.id}/${i.random_suffix_id || 0}`;
        const meta = metadata.get(id) ?? {};
        for (const field of [
          "name",
          "suffix_name",
          "quality",
          "icon",
          "stats",
          "weapon",
          "weapon_type",
        ])
          if (i[field]) meta[field] = i[field];
        metadata.set(id, meta);
        if (i.icon) artwork.set(i.id, i.icon);
      }
      if (item.enchant && item.enchant_name) {
        const saved = enchants.get(item.enchant);
        enchants.set(item.enchant, {
          enchant_name: item.enchant_name,
          enchant_spell_id: item.enchant_spell_id || saved?.enchant_spell_id,
        });
      }
    }
  }
  const name = (hand) => {
    const meta = metadata.get(key(hand));
    const base = meta?.name || `Item #${hand.id}`;
    if (!hand.suffix) return base;
    const suffix = meta?.suffix_name || `suffix ${hand.suffix}`;
    return base.endsWith(suffix) ? base : `${base} · ${suffix}`;
  };
  const effect = (hand) =>
    hand.enchant
      ? `${enchants.get(hand.enchant)?.enchant_name ?? "Effect"} #${hand.enchant}`
      : "No enchant";
  const fixedGear = result.best.gear.filter(
    (i) => !["ItemSlotMainHand", "ItemSlotOffHand"].includes(i.slot),
  );
  const fixedGearFactions = ["Alliance", "Horde"].filter((side) =>
    fixedGear.every((item) => usable({ item }, side)),
  );
  const label = metric.toUpperCase();
  const ranked = Object.entries(c.records)
    .filter(([, r]) => eligible(r, c, list, result.best.constraints))
    .sort(
      ([a, x], [b, y]) =>
        (x.metrics[metric].Mean - y.metrics[metric].Mean) * (metric === "tmi" ? 1 : -1) ||
        a.localeCompare(b),
    );
  const ranks = new Map(ranked.map(([id], i) => [id, i]));
  function groupPanel([title, hand, style]) {
    const paired = style === "pair";
    const other = hand === "main_hand" ? "off_hand" : "main_hand";
    const groups = [];
    for (const [itemKey, ids] of Object.entries(
      hand === "main_hand" ? c.main_hands : c.off_hands,
    )) {
      const records = [...new Set(ids)]
        .filter(
          (id) =>
            ranks.has(id) &&
            key(c.records[id][hand]) === itemKey &&
            (c.records[id].style === style ||
              (hand === "main_hand" && paired && c.records[id].style === "main_hand_only")),
        )
        .sort(
          (a, b) =>
            Number(c.records[a].style === "main_hand_only") -
              Number(c.records[b].style === "main_hand_only") || ranks.get(a) - ranks.get(b),
        );
      if (records.length) groups.push(records);
    }
    groups.sort((a, b) => ranks.get(a[0]) - ranks.get(b[0]));
    const renderGroup = (ids, index) => {
      const leader = c.records[ids[0]],
        focal = name(leader[hand]);
      const count = new Set(
        ids.filter((id) => c.records[id].style === "pair").map((id) => key(c.records[id][other])),
      ).size;
      const change = (r) =>
        `${r.comparison.delta > 0 ? "+" : ""}${r.comparison.delta.toFixed(2)}${r.comparison.absolute ? " " + label : "%"}`;
      const summary = (r) =>
        `${r.style === "pair" ? name(r[other]) + " · " : r.style === "main_hand_only" ? "Main hand alone · " : ""}${number(r.metrics[metric].Mean)} ${label} · ${change(r)} vs BiS`;
      const body = rows(ids, (id) => {
        const r = c.records[id];
        const allowed = [
          "Any",
          ...fixedGearFactions.filter((side) =>
            usable({ item: r.main_hand, paired_with: r.off_hand }, side),
          ),
        ];
        const sources = r[hand].sources?.map((s) => s.category) ?? [];
        if (!sources.length) sources.push("unknown");
        for (const s of sources) sourceCategories.add(s);
        return `<tr data-style="${r.style}" data-request="${escapeHtml(id)}" data-order="${ranks.get(id)}" data-partner="${escapeHtml(key(r[other]))}" data-allowed="${allowed.join(" ")}" data-origin="${escapeHtml(sources.join(" "))}" data-leader="${escapeHtml(summary(r))}"><td><button type="button" data-select-setup>${escapeHtml(name(r.main_hand))}${r.off_hand.id ? " + " + escapeHtml(name(r.off_hand)) : ""}</button></td><td>${escapeHtml(effect(r.main_hand))}</td><td>${r.off_hand.id ? escapeHtml(effect(r.off_hand)) : "Empty hand"}</td><td>${number(r.metrics[metric].Mean)}</td><td>${change(r)} ± ${number(r.comparison.error95)}${r.comparison.absolute ? " " + label : "%"}</td></tr>`;
      });
      return `<details data-weapon${index >= 5 ? " hidden" : ""}><summary><strong>${escapeHtml(focal)}</strong> ${paired ? `<span data-partners>${count} measured partner${count === 1 ? "" : "s"}</span>` : ""}<small data-best>${escapeHtml(summary(leader))}</small></summary>${table(["Setup", "Main-hand enchant", "Off-hand enchant", label, "Change vs BiS"], body)}</details>`;
    };
    return `<section data-hand-panel id="measured-${paired ? hand : style}"><h3>${title}${paired ? " · best among measured partners" : ""}</h3><div data-weapons>${rows(groups, renderGroup)}</div><p data-no-setups${groups.length ? " hidden" : ""}>No measurement for this setup under these filters.</p><button type="button" data-more-weapons aria-expanded="false"${groups.length <= 5 ? " hidden" : ""}>Show all weapons</button></section>`;
  }
  const restricted = fixedGear
    .filter((i) => i.restrictions?.length)
    .map((i) => `${i.name} (${i.restrictions.map((r) => restriction(r, i.sources)).join(", ")})`);
  const auditLinks = provisional
    ? ["ItemSlotMainHand", "ItemSlotOffHand"]
        .filter((slot) => result.audit_panels[slot])
        .map(
          (slot) =>
            `<a href="#${primary ? "audit" : "alt"}-${slot}">Audited ${words(slot).toLowerCase()} setups</a>`,
        )
        .join(" · ")
    : "";
  if (!primary)
    return `<section class="weapon-comparison" data-reference-style="${ref.style}">${heading}${auditLookup()}${auditLinks && `<p>${auditLinks}</p>`}${handAudits}<p>Measured on ${escapeHtml(words(result.race))} against this build’s overall BiS. Coverage is partial.${metric === "tmi" ? " Lower TMI is better." : ""}${restricted.length ? " Restricted reference gear · " + escapeHtml(restricted.join(", ")) : ""}</p><p data-alternate-style></p>${panels.map(groupPanel).join("")}<output data-selected-setup aria-live="polite"></output></section>`;

  const combination = (r) => key(r.main_hand) + "+" + key(r.off_hand);
  const proofs = new Map();
  const candidates = ranked.flatMap(([request, r]) => {
    if (
      ![r.main_hand, r.off_hand].every(
        (hand) => hand && [hand.id, hand.suffix, hand.enchant].every(Number.isInteger),
      ) ||
      !["pair", "two_hand"].includes(r.style) ||
      combination(r) === combination(ref)
    )
      return [];
    const hands = [r.main_hand, r.off_hand].filter((h) => h.id);
    if (
      !r.main_hand.id ||
      (r.style === "two_hand" && (r.off_hand.suffix || r.off_hand.enchant)) ||
      hands.length !== (r.style === "pair" ? 2 : 1)
    )
      return [];
    const routes = hands.map((h) =>
      (h.sources ?? [])
        .filter((s) => s.category !== "unknown" && Object.hasOwn(categories, s.category))
        .map((s) => ({
          category: s.category,
          sides: ["Alliance", "Horde"].filter(
            (side) => usable({ item: h }, side) && (!s.side || s.side === side),
          ),
          label:
            source(s, true, true) +
            (s.side && s.category !== "quest" ? " · " + escapeHtml(s.side) : ""),
        })),
    );
    for (const hand of routes) for (const route of hand) sourceCategories.add(route.category);
    const defaultSide = ["Alliance", "Horde"].find((side) =>
      routes.every((hand) => hand.some((route) => route.sides.includes(side))),
    );
    if (!defaultSide) return [];
    const signature = comparisonSignature(r, request);
    if (!proofs.has(signature)) proofs.set(signature, proofs.size);
    const proof = proofs.get(signature);
    return [
      {
        request,
        proof,
        mh: key(r.main_hand),
        oh: key(r.off_hand),
        ids: [r.main_hand.id, r.main_hand.suffix, r.off_hand.id, r.off_hand.suffix],
        restricted: hands.filter((h) => h.restrictions?.length).length,
        pvp: hands.filter((h) => !h.sources.some((s) => s.category !== "pvp")).length,
        enchants: hands.map(
          (h) =>
            enchant({
              enchant: h.enchant,
              enchant_name: `Enchant #${h.enchant}`,
              ...enchants.get(h.enchant),
            }) || "No enchant",
        ),
        chips: setupStatChanges(r, ref, metadata, result.stat_weights),
        mhEnchant: r.main_hand.enchant,
        ohEnchant: r.off_hand.enchant,
        combination: combination(r),
        names: hands.map((h) =>
          itemLink({
            quality: "common",
            icon: artwork.get(h.id),
            ...metadata.get(key(h)),
            id: h.id,
            name: name(h),
          }),
        ),
        routes,
        mean: r.metrics.dps.Mean,
        delta: r.comparison.delta,
        error: r.comparison.error95,
        absolute: r.comparison.absolute,
      },
    ];
  });
  const identity = (a, b) => {
    for (let i = 0; i < a.ids.length; i++) if (a.ids[i] !== b.ids[i]) return a.ids[i] - b.ids[i];
    return (
      a.mhEnchant - b.mhEnchant || a.ohEnchant - b.ohEnchant || a.request.localeCompare(b.request)
    );
  };
  candidates
    .sort((a, b) => a.restricted - b.restricted || a.pvp - b.pvp || identity(a, b))
    .forEach((r, i) => {
      r.preference = i;
    });
  candidates
    .sort((a, b) => b.mean - a.mean || identity(a, b))
    .forEach((r, i) => {
      r.rank = i;
    });
  candidates.sort(
    (a, b) =>
      b.mean - a.mean ||
      a.mhEnchant - b.mhEnchant ||
      a.ohEnchant - b.ohEnchant ||
      a.request.localeCompare(b.request),
  );
  const audit = provisional
    ? `<details><summary>Audited weapon setups</summary>${auditLookup()}${auditLinks}${handAudits}</details>`
    : "";
  return weaponPanel(result, candidates, audit, { top, perSource }, sourceCategories);
}

function weaponPanel(result, candidates, audit, limits, sourceCategories) {
  const equipped = result.best.gear.filter((i) =>
    ["ItemSlotMainHand", "ItemSlotOffHand"].includes(i.slot),
  );
  const replacementSides = ["Alliance", "Horde"].filter((side) =>
    equipped.some((item) => !usable({ item }, side)),
  );
  const reference = equipped
    .map(
      (i) =>
        itemName(i) +
        " · " +
        escapeHtml(i.enchant_name || (i.enchant ? "Effect #" + i.enchant : "No enchant")),
    )
    .join(" + ");
  const limit = sourceCategories.size === 1 ? limits.perSource : limits.top;
  const ref = Object.fromEntries(
    [
      ["mh", "ItemSlotMainHand"],
      ["oh", "ItemSlotOffHand"],
    ].map(([k, slot]) => [k, String(equipped.find((i) => i.slot === slot)?.id ?? 0)]),
  );
  // Intern the already escaped item, enchant, route and chip markup. The
  // static asset pass can resolve icons inside this inert template as usual.
  const fragments = new Map();
  function intern(html) {
    if (!fragments.has(html)) fragments.set(html, fragments.size);
    return fragments.get(html);
  }
  const model = candidates.map(
    ({
      combination,
      proof,
      mh,
      oh,
      preference,
      rank,
      routes,
      names,
      enchants,
      chips,
      delta,
      error,
      absolute,
    }) => ({
      combination,
      proof,
      mh,
      oh,
      preference,
      rank,
      delta,
      error,
      absolute,
      names: names.map(intern),
      enchants: enchants.map(intern),
      chips: intern(chips),
      routes: routes.map((h) => h.map((r) => ({ ...r, label: intern(r.label) }))),
    }),
  );
  const content = [...fragments.keys()];
  const { groups } = selectWeaponSetups(model, "Any", () => true, limit, "all", ref);
  const body = weaponRowsHtml(groups, (i) => content[i], "all");
  const largest = Math.max(0, ...groups.map((g) => Math.abs(g.rep.record.delta))) || 1;
  const noOff = ref.oh === "0";
  const selector = `<label class="weapon-selector">Show <select id="weapon-mode"><option value="all">All weapons</option><option value="mh" data-reference="${escapeHtml(equipped.find((i) => i.slot === "ItemSlotMainHand")?.name ?? "")}">Replace main hand</option><option value="oh" data-reference="${escapeHtml(equipped.find((i) => i.slot === "ItemSlotOffHand")?.name ?? "")}"${noOff ? " disabled" : ""}>Replace off hand</option></select></label> <small data-mode-target hidden></small>${noOff ? "<small>Unrestricted BiS has no off hand to replace</small>" : ""}`;
  return `<p class="weapon-reference">Unrestricted BiS<span hidden data-replacement-sides="${replacementSides.join(" ")}"> · ${reference}</span> · Measured on ${escapeHtml(words(result.race))}</p><details class="slot-panel" id="weapon-alternatives" style="--largest:${largest}"><summary><strong id="weapon-heading">Weapons</strong><span class="weapon-control">Alternatives (<span data-weapon-count>${groups.length}</span>)</span></summary><p data-weapon-challenger hidden>Alternatives were measured for the ${escapeHtml(words(result.race))} BiS.</p><div data-weapon-results data-mh="${ref.mh}" data-oh="${ref.oh}">${selector}<template data-weapon-fragments>${content.map((html) => `<div>${html}</div>`).join("")}</template><script type="application/json">${JSON.stringify(model).replaceAll("<", "\\u003c")}</script><div data-weapon-list${groups.length ? "" : " hidden"}>${table(["Weapon and acquisition", "DPS change ± 95%", "Stat differences"], body)}</div><p data-weapon-empty${groups.length ? " hidden" : ""}>No qualifying measured weapon alternatives were published for this selection.</p>${audit}</div></details>`;
}
