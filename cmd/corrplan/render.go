package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// maxLines bounds a list of members or diff lines in the readable report (the -json records are complete).
const maxLines = 12

// WriteText prints the summary table first, then every live service before and after.
func WriteText(w io.Writer, r *Report) {
	writeSummary(w, r)
	var detail, plain []ServiceReport
	for _, sr := range r.Services {
		if needsDetail(sr) {
			detail = append(detail, sr)
		} else {
			plain = append(plain, sr)
		}
	}
	fmt.Fprintf(w, "\nSERVICES WITH A CHANGE, A GROUP OR A RELATION (%d)\n", len(detail))
	for _, sr := range detail {
		writeService(w, sr)
	}
	fmt.Fprintf(w, "\nSERVICES WITHOUT ANY OF THESE: membership and path stay as they are (%d)\n", len(plain))
	for _, sr := range plain {
		fmt.Fprintf(w, "  = %s  members %d  %s\n", label(sr), sr.MembersAfter, pathWord(sr.Path))
	}
}

func needsDetail(sr ServiceReport) bool {
	return sr.Change != ChangeSame || len(sr.Groups) > 0 || len(sr.RelBefore) > 0 || len(sr.RelAfter) > 0 || sr.Path.Err != "" ||
		(sr.Path.Before && !sr.Path.Same)
}

func label(sr ServiceReport) string {
	if sr.ID == "" {
		return fmt.Sprintf("%q (new)", sr.Name)
	}
	return fmt.Sprintf("%q #%s", sr.Name, short(sr.ID))
}

func pathWord(p PathReport) string {
	switch {
	case p.Err != "":
		return "path: ERROR " + p.Err
	case !p.Built:
		return "path: -"
	case !p.Before:
		return fmt.Sprintf("path: new (%d groups, %d legs)", p.Groups, p.Legs)
	case p.Same:
		return "path: same"
	}
	return fmt.Sprintf("path: changed (%d groups, %d legs)", p.Groups, p.Legs)
}

func writeSummary(w io.Writer, r *Report) {
	s := r.Summary
	model := r.Model
	if model == "" {
		model = "legacy"
	}
	fmt.Fprintf(w, "corrplan: dry run of redundancy_model=%s against the stored services (read only: nothing is written, no device is contacted)\n\n", model)
	fmt.Fprintln(w, "SUMMARY")
	fmt.Fprintf(w, "  services                          before %d   after %d\n", s.Before, s.After)
	fmt.Fprintf(w, "  kept, members unchanged           %d\n", s.Same)
	fmt.Fprintf(w, "  kept, members changed (id kept)   %d   members gained %d, lost %d\n", s.Keep, s.Gained, s.Lost)
	fmt.Fprintf(w, "  created                           %d   (%d members), without a clear reason %d\n", s.Create, s.CreatedMembers, s.CreateNoReason)
	fmt.Fprintf(w, "  retired                           %d   forwarded %d, WITHOUT a forward %d\n", s.Retire, s.Forward, s.RetireNoForward)
	fmt.Fprintf(w, "  backup relations                  before %d   after %d   (%d added, %d removed)\n", s.RelBefore, s.RelAfter, s.RelAdd, s.RelRemove)
	fmt.Fprintf(w, "  redundancy groups                 %s\n", counts(s.Groups))
	fmt.Fprintf(w, "  group states from the live flags  %s\n", counts(s.States))
	fmt.Fprintf(w, "  paths (groups graph v3)           same %d, changed %d, new %d, not built %d\n", s.PathsSame, s.PathsChanged, s.PathsNew, s.PathsErr)
	if r.OK() {
		fmt.Fprintln(w, "RESULT: OK, nothing stops the switch (every retire has a forward, every create has a reason, every path builds)")
		return
	}
	fmt.Fprintf(w, "RESULT: NOT OK, %d problem(s) stop the switch:\n", len(r.Problems))
	for _, p := range r.Problems {
		fmt.Fprintf(w, "  ! %s\n", p)
	}
}

func counts(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	total := 0
	for k, n := range m {
		keys = append(keys, k)
		total += n
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return fmt.Sprintf("total %d: %s", total, strings.Join(parts, ", "))
}

func writeService(w io.Writer, sr ServiceReport) {
	mark := map[string]string{ChangeSame: "=", ChangeKeep: "~", ChangeCreate: "+", ChangeRetire: "-", ChangeForward: ">"}[sr.Change]
	head := fmt.Sprintf("\n%s %s  %s", mark, label(sr), strings.ToUpper(sr.Change))
	switch sr.Change {
	case ChangeCreate:
		head += fmt.Sprintf("  members %d", sr.MembersAfter)
	case ChangeRetire, ChangeForward:
		head += fmt.Sprintf("  members %d", sr.MembersBefore)
	default:
		head += fmt.Sprintf("  members %d -> %d", sr.MembersBefore, sr.MembersAfter)
	}
	fmt.Fprintln(w, head)
	if len(sr.Devices) > 0 {
		fmt.Fprintf(w, "    devices: %s\n", strings.Join(sr.Devices, ", "))
	}
	if sr.Reason != nil {
		clear := "clear reason"
		if !sr.Reason.Clear {
			clear = "NO CLEAR REASON"
		}
		fmt.Fprintf(w, "    why created (%s): %s\n", clear, sr.Reason.Text)
	}
	if sr.ForwardTo != "" {
		fmt.Fprintf(w, "    forwarded to: %s (history stays on the old row)\n", sr.ForwardTo)
	}
	if sr.Change == ChangeRetire {
		fmt.Fprintln(w, "    RETIRED WITHOUT A FORWARD")
	}
	if len(sr.CreatedFrom) > 0 {
		fmt.Fprintf(w, "    services split off it: %s\n", strings.Join(sr.CreatedFrom, ", "))
	}
	list(w, "members lost", sr.Lost)
	list(w, "members gained", sr.Gained)
	if len(sr.RelBefore)+len(sr.RelAfter) > 0 {
		fmt.Fprintf(w, "    backup services before: %s\n", orNone(sr.RelBefore))
		fmt.Fprintf(w, "    backup services after:  %s\n", orNone(sr.RelAfter))
	}
	if sr.Change != ChangeRetire && sr.Change != ChangeForward {
		fmt.Fprintf(w, "    %s\n", pathWord(sr.Path))
		if sr.Path.Before && !sr.Path.Same {
			n := len(sr.Path.Diff)
			for i, d := range sr.Path.Diff {
				if i == maxLines {
					fmt.Fprintf(w, "      ... %d more lines\n", n-maxLines)
					break
				}
				fmt.Fprintf(w, "      %s\n", d)
			}
		}
	}
	for _, g := range sr.Groups {
		mode := g.Mode
		if mode == "" {
			mode = "mode not stated"
		}
		fmt.Fprintf(w, "    group %s (%s, %s, %s) owner %s  state %s [%s]", g.Level, g.Selection, mode, g.Source, g.Owner, g.State, g.Basis)
		if g.Note != "" {
			fmt.Fprintf(w, "  note: %s", g.Note)
		}
		fmt.Fprintln(w)
		for i, l := range g.Legs {
			act := "activity unknown"
			if l.Active != nil {
				act = map[bool]string{true: "ACTIVE", false: "standby"}[*l.Active]
			}
			where := "in the service"
			if !l.InService {
				where = "referenced only (another service or device)"
			}
			if l.Entity == "virtual alternate" {
				where = "no input"
			}
			fmt.Fprintf(w, "      leg %d %-9s #%d %s  [%s; %s]\n", i, l.Role, l.Index, l.Entity, act, where)
		}
	}
}

func list(w io.Writer, what string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "    %s (%d):\n", what, len(items))
	for i, it := range items {
		if i == maxLines {
			fmt.Fprintf(w, "      ... %d more\n", len(items)-maxLines)
			break
		}
		fmt.Fprintf(w, "      %s\n", it)
	}
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, "; ")
}

// WriteJSON prints one redgroup.ShadowRecord per line.
func WriteJSON(w io.Writer, r *Report) error {
	enc := json.NewEncoder(w)
	for _, rec := range r.Records {
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
	return nil
}
