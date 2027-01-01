package users

import "testing"

func TestRepairConnectionBookLinks(t *testing.T) {
	s := openTestStore(t)
	if err := s.Bootstrap("reader", "password"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceConnectionSnapshot("reader", "hardcover", []ConnectionShelf{{RemoteKey: "read", Name: "Read"}},
		[]ConnectionItem{
			{RemoteShelfKey: "read", ExternalID: "1", Title: "Recovered", LocalBookID: 10},
			{RemoteShelfKey: "read", ExternalID: "2", Title: "Missing", LocalBookID: 99},
			{RemoteShelfKey: "read", ExternalID: "3", Title: "Healthy", LocalBookID: 30},
		}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.RepairConnectionBookLinks(map[int64]bool{20: true, 30: true}, map[int64]int64{10: 11, 11: 20}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := s.ConnectionItems("reader", "hardcover", "read")
	if err != nil || len(items) != 3 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	expected := map[string]int64{"1": 20, "2": 0, "3": 30}
	for _, item := range items {
		if item.LocalBookID != expected[item.ExternalID] {
			t.Errorf("item %s link = %d, want %d", item.ExternalID, item.LocalBookID, expected[item.ExternalID])
		}
	}
}
