package httpx

// IsUUID reports whether s is a UUID in its canonical text form (8-4-4-4-12 hexadecimal digits).
//
// Handlers use it before an identifier from a URL or a query string reaches a query that compares the uuid column
// itself (id = $1::uuid), which lets PostgreSQL use the index. Comparing the column cast to text
// (id::text = $1) cannot use an index and reads the whole table. A value that is not a UUID cannot name any row, so the
// handler treats it as "not found" instead of sending it to the database, where the cast would raise an error.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// UUIDs returns the elements of ids that are UUIDs.
func UUIDs(ids []string) []string {
	out := ids[:0:0]
	for _, id := range ids {
		if IsUUID(id) {
			out = append(out, id)
		}
	}
	return out
}
