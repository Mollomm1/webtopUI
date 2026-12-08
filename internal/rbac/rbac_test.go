package rbac

import "testing"

func TestSet(t *testing.T) {
	admin := NewSet(All)
	op := NewSet(SessionsView, SessionsManage)
	if !admin.Has(AuditView) || !admin.Covers(op) {
		t.Fatal("* must grant everything")
	}
	if op.Has(UsersManage) || !op.Has(SessionsView) {
		t.Fatal("Has")
	}
	if op.Covers(NewSet(SessionsView, SessionsShadow)) {
		t.Fatal("must not cover a permission it lacks")
	}
	if op.Covers(admin) {
		t.Fatal("must not cover *")
	}
	if !op.Covers(NewSet()) {
		t.Fatal("empty set is always covered")
	}
	for _, d := range Defs {
		if !Valid(d.Key) || d.Label == "" || d.Category == "" {
			t.Errorf("bad def %+v", d)
		}
	}
	if Valid("nope") {
		t.Error("unknown permission accepted")
	}
}
