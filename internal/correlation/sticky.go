// Owner: WP13 (docs/REDUNDANCY_DELTAS.md section 5, rule 4). The sticky same-programme rule for the TS-backup join and
// the generalised leg join. WP3b calls it and records the verdict with redstore.SetProgramme.
package correlation

// sameProgrammeSticky says whether an upstream output service is the same programme as the owner of a leg: the strict
// identity of tsbackup.go sameProgramme (nameMatch) made sticky. The outgoing service takes the active service's name
// after an upstream failover (guide p.1003), so a pairing that was already a member of the stored service (alreadyMember:
// the upstream output service entity is a member of it) stays matched while the SID is equal, whatever its name is
// now. A first-time pairing needs the normal match. SID equality alone never joins (lab: SID 1 everywhere).
// The legacy model does not call it.
func sameProgrammeSticky(nameMatch, sidEqual, alreadyMember bool) bool {
	return nameMatch || (alreadyMember && sidEqual)
}

// sameProgrammeOf is sameProgrammeSticky for the pieces the TS-backup join has at hand: the owner's service ID and
// folded names, and the upstream output service reference o. nameMatch is the strict identity sameProgramme (a name
// in common, or the same SID when neither side has a name); sidEqual is an equal known SID.
func sameProgrammeOf(sid int, names []string, o svcRef, alreadyMember bool) bool {
	return sameProgrammeSticky(sameProgramme(sid, names, o), sid > 0 && sid == o.sid, alreadyMember)
}
