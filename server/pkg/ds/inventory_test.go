package ds

import (
	"testing"

	"github.com/tristanbatchler/TwilightGroveOnline/server/internal/objs"
)

func TestRemoveMoreThanOwnedDoesNotWrapAround(t *testing.T) {
	item := objs.Item{Name: "Golden bars"}
	inv := NewInventory()
	inv.AddItem(item, 5)

	if remaining := inv.RemoveItem(item, 6); remaining != 0 {
		t.Fatalf("remaining = %d, want 0", remaining)
	}
	if quantity := inv.GetItemQuantity(item); quantity != 0 {
		t.Fatalf("quantity = %d, want 0", quantity)
	}
}
