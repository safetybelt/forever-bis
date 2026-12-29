// The first member supplies the complete ranking key. The preferred member
// supplies display fields only. The opposite hand is fixed for every fold.
function foldWeaponChoices(choices, fixedHand) {
  const groups = new Map();
  for (const choice of choices) {
    const { record } = choice;
    const key = [record.proof, record[fixedHand], record.oh === "0/0"].join(":");
    let group = groups.get(key);
    if (!group) {
      group = { first: choice, rep: choice, members: [] };
      groups.set(key, group);
    }
    group.members.push(choice);
    if (record.preference < group.rep.record.preference) group.rep = choice;
  }
  return [...groups.values()];
}

function selectWeaponSetups(records, side, includesSource, limit, mode, reference) {
  const best = new Map();
  // Records arrive in descending mean order with the exact-enchant tie breaks.
  for (const record of records) {
    if (mode === "mh" && record.mh.split("/")[0] === reference.mh) continue;
    if (mode === "oh" && record.oh.split("/")[0] === reference.oh) continue;
    if (best.has(record.combination)) continue;
    for (const faction of side === "Any" ? ["Alliance", "Horde"] : [side]) {
      const routes = record.routes.map((hand) =>
        hand.findIndex((route) => route.sides.includes(faction) && includesSource(route.category)),
      );
      if (routes.every((index) => index >= 0)) {
        best.set(record.combination, { record, routes });
        break;
      }
    }
  }
  const focal = mode === "oh" ? "oh" : "mh";
  const byWeapon = new Map();
  for (const choice of [...best.values()].sort((a, b) => a.record.rank - b.record.rank)) {
    const r = choice.record;
    const key = r.oh === "0/0" ? "staff:" + r.mh : "pair:" + r[focal];
    if (!byWeapon.has(key)) byWeapon.set(key, []);
    byWeapon.get(key).push(choice);
  }
  const leaders = [];
  for (const choices of byWeapon.values()) {
    const [leading, ...partners] = foldWeaponChoices(choices, focal);
    leaders.push({ ...leading.first, leading, partners });
  }
  // Staves always have the same explicit empty opposite hand, in every mode.
  const paired = leaders.filter((l) => l.record.oh !== "0/0");
  const staves = leaders.filter((l) => l.record.oh === "0/0");
  const groups = [
    ...foldWeaponChoices(paired, focal === "mh" ? "oh" : "mh"),
    ...foldWeaponChoices(staves, "oh"),
  ].sort((a, b) => a.first.record.rank - b.first.record.rank);
  return { groups: groups.slice(0, limit), qualifying: best.size };
}

function weaponRowsHtml(groups, fragment, mode) {
  function hands({ record: r, routes }) {
    const pair = r.oh !== "0/0";
    const switchStyle = !pair && mode === "oh";
    return (
      (switchStyle
        ? '<small class="weapon-switch">Switch to two-hander — replaces both hands</small>'
        : "") +
      "<div data-hands>" +
      r.names
        .map(
          (name, i) =>
            `<div data-hand>${pair ? `<span class="hand-label">${i ? "OH" : "MH"}</span> ` : switchStyle ? "<small>Two-hander</small>" : ""}${fragment(name)}<small class="weapon-enchant">${fragment(r.enchants[i])}</small><small>${fragment(r.routes[i][routes[i]].label)}</small></div>`,
        )
        .join("") +
      "</div>"
    );
  }
  function cells(choice, tag) {
    const r = choice.record;
    const unit = r.absolute ? " DPS" : "%";
    return `<${tag}>${hands(choice)}</${tag}><${tag} class="weapon-dps"><div class="weapon-change loss${r.delta > 0 ? " gain" : ""}" style="--amount:${Math.abs(r.delta)}">${r.delta < 0 ? "−" : "+"}${Math.abs(r.delta).toFixed(2)}${unit} <em>± ${r.error.toFixed(2)}${unit}</em></div></${tag}><${tag} class="weapon-chips">${fragment(r.chips)}</${tag}>`;
  }
  function nested(choice, disclosures = "") {
    return `<div class="weapon-child" data-setup="${choice.record.combination}">${cells(choice, "div")}${disclosures ? `<div class="weapon-expansions">${disclosures}</div>` : ""}</div>`;
  }
  function identical(extra, render) {
    return extra.length
      ? `<details class="weapon-identical" data-identical><summary>+${extra.length} identical</summary>${extra.map(render).join("")}</details>`
      : "";
  }
  function partners(leader) {
    const count = leader.partners.length;
    if (!count) return "";
    const limit = 5;
    const label = count > limit ? `top ${limit} of ${count}` : count;
    return `<details data-partners-list><summary>Other measured partners (${label})</summary>${leader.partners
      .slice(0, limit)
      .map((g) =>
        nested(
          g.rep,
          identical(
            g.members.filter((m) => m !== g.rep),
            (m) => nested(m),
          ),
        ),
      )
      .join("")}</details>`;
  }
  function withinFocal(leader, shown) {
    return (
      identical(
        leader.leading.members.filter((m) => m !== shown),
        (m) => nested(m),
      ) + partners(leader)
    );
  }
  return groups
    .map((group) => {
      const leader = group.rep;
      // A cross-focal fold was proved with the actual leading partner. Keep
      // that partner fixed even if another equivalent partner is preferred.
      const shown = group.members.length > 1 ? leader.leading.first : leader.leading.rep;
      const extras =
        withinFocal(leader, shown) +
        identical(
          group.members.filter((m) => m !== leader),
          (m) => nested(m.leading.first, withinFocal(m, m.leading.first)),
        );
      return `<tr data-combination="${shown.record.combination}">${cells(shown, "td")}${extras ? `<td class="weapon-expansions">${extras}</td>` : ""}</tr>`;
    })
    .join("");
}
if (typeof module !== "undefined") module.exports = { selectWeaponSetups, weaponRowsHtml };
