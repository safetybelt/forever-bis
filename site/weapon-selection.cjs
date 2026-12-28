/** Records arrive in descending mean order, with exact enchant and request tie breaks. */
function selectWeaponSetups(records, side, includesSource, limit) {
  const best = new Map();
  for (const record of records) {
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
  const groups = [];
  const byProof = new Map();
  // Prefer the usual representative. Once a group varies one hand, its other hand stays fixed.
  for (const member of [...best.values()].sort(
    (a, b) => a.record.preference - b.record.preference,
  )) {
    const { proof, mh, oh } = member.record;
    const peers = byProof.get(proof) ?? [];
    const group = peers.find(
      (g) =>
        (g.fixed !== "oh" && g.rep.record.mh === mh) ||
        (g.fixed !== "mh" && g.rep.record.oh === oh),
    );
    if (group) {
      group.fixed = group.rep.record.mh === mh ? "mh" : "oh";
      group.others.push(member);
    } else {
      const fresh = { rep: member, others: [] };
      peers.push(fresh);
      byProof.set(proof, peers);
      groups.push(fresh);
    }
  }
  groups.sort((a, b) => a.rep.record.rank - b.rep.record.rank);
  return { groups: groups.slice(0, limit), qualifying: best.size };
}
if (typeof module !== "undefined") module.exports = selectWeaponSetups;
