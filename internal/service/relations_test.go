package service

import "testing"

func TestBackupActiveNote(t *testing.T) {
	if got, want := BackupActiveNote("Jackpot", "xCoder 01"), "Carrying a different programme: on air with Jackpot (xCoder 01)"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}
