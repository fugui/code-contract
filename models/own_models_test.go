package models

import (
	"reflect"
	"testing"
)

func TestOwnModels_ExcludesSharedTables(t *testing.T) {
	own := OwnModels()
	if len(own) == 0 {
		t.Fatal("OwnModels returned empty slice")
	}
	forbidden := map[reflect.Type]string{
		reflect.TypeOf(&Department{}):  "Department",
		reflect.TypeOf(&User{}):        "User",
		reflect.TypeOf(&Repository{}):  "Repository",
		reflect.TypeOf(&SysAuditLog{}): "SysAuditLog",
	}
	for _, m := range own {
		if name, bad := forbidden[reflect.TypeOf(m)]; bad {
			t.Fatalf("OwnModels must not include shared model %s", name)
		}
	}
}
