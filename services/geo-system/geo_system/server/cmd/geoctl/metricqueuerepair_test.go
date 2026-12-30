package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestMetricQueueRepairInputGuards(t *testing.T) {
	ids, err := parseTaskIDs("1523, 1539,1555")
	if err != nil || len(ids) != 3 || ids[1] != 1539 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
	for _, bad := range []string{"", "1,1", "-1", "1,abc", "1,"} {
		if _, err := parseTaskIDs(bad); err == nil {
			t.Errorf("accepted invalid ids %q", bad)
		}
	}
	dir := t.TempDir()
	manifest := filepath.Join(dir, "manifest.json")
	if err := writeNewManifest(manifest, []byte("test")); err != nil {
		t.Fatal(err)
	}
	if err := writeNewManifest(manifest, []byte("overwrite")); err == nil {
		t.Fatal("existing manifest was overwritten")
	}
	info, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("manifest mode=%v", info.Mode())
	}
	if err := requireNonemptyBackup(manifest); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("test"))
	if err := verifyBackup(manifest, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackup(manifest, hex.EncodeToString(make([]byte, 32))); err == nil {
		t.Fatal("wrong backup SHA accepted")
	}
	if err := requireNonemptyBackup(filepath.Join(dir, "absent")); err == nil {
		t.Fatal("missing backup accepted")
	}
}
