package generation

import "testing"

func TestWorkerReservesOnlyOneSlotPerTenant(t *testing.T) {
	w := &Worker{}
	if !w.reserveTenant(1) {
		t.Fatal("first tenant reservation should succeed")
	}
	if w.reserveTenant(1) {
		t.Fatal("same tenant must not occupy a second worker")
	}
	if !w.reserveTenant(2) {
		t.Fatal("different tenant should reserve in parallel")
	}
	w.releaseTenant(1)
	if !w.reserveTenant(1) {
		t.Fatal("tenant should reserve again after release")
	}
}
