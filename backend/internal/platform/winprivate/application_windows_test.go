//go:build windows

package winprivate

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestApplicationFilePinsApprovedContent(t *testing.T) {
	tree, path := publicationFixture(t)
	unit, e := tree.CreateUnit("unit-one", testApplicationSID)
	if e != nil {
		t.Fatal(e)
	}
	if e = unit.CreateFile("wrapper.json", []byte("fixed config")); e != nil {
		t.Fatal(e)
	}
	unit.Close()
	owner, e := currentSID()
	if e != nil {
		t.Fatal(e)
	}
	name := filepath.Join(path, "unit-one", "wrapper.json")
	file, e := openApplicationFile(name, owner, testApplicationSID)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := io.ReadAll(file)
	if e != nil || string(raw) != "fixed config" {
		file.Close()
		t.Fatal(string(raw), e)
	}
	if e = os.WriteFile(name, []byte("replace"), 0600); e == nil {
		file.Close()
		t.Fatal("pinned executable/config can be overwritten")
	}
	if e = os.Remove(name); e == nil {
		file.Close()
		t.Fatal("pinned executable/config can be deleted")
	}
	file.Close()
	directory := filepath.Dir(name)
	pinned, e := openApplicationObject(directory, owner, testApplicationSID, true)
	if e != nil {
		t.Fatal(e)
	}
	publisher, e := tree.OpenUnit("unit-one", testApplicationSID)
	if e != nil {
		pinned.Close()
		t.Fatal("live application prevented trusted publication", e)
	}
	publisher.Close()
	if e = os.Rename(directory, directory+"-moved"); e == nil {
		pinned.Close()
		t.Fatal("pinned payload directory renamed")
	}
	pinned.Close()
	if file, e = openApplicationFile(name, owner, otherApplicationSID); e == nil {
		file.Close()
		t.Fatal("wrong application identity")
	}
	if e = RequireApplicationIdentity(testApplicationSID); e == nil {
		t.Fatal("ordinary user adopted virtual service identity")
	}
	if file, e = OpenApplicationFile(name, testApplicationSID); e == nil {
		file.Close()
		t.Fatal("production wrapper identity gate bypassed")
	}
}
