package names

import (
	"reflect"
	"testing"
	"time"
)

var base = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func item(id, name string, minutes int) Item {
	return Item{ID: id, Name: name, CreatedAt: base.Add(time.Duration(minutes) * time.Minute)}
}

func TestAssignKeepsUniqueNames(t *testing.T) {
	got := Assign([]Item{item("1", "a.jpg", 0), item("2", "b.jpg", 1)})
	want := map[string]string{"1": "a.jpg", "2": "b.jpg"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAssignSuffixesLaterDuplicates(t *testing.T) {
	items := []Item{item("1", "cat.jpg", 0), item("2", "cat.jpg", 1), item("3", "cat.jpg", 2)}
	want := map[string]string{"1": "cat.jpg", "2": "cat (2).jpg", "3": "cat (3).jpg"}
	if got := Assign(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	reversed := []Item{items[2], items[1], items[0]}
	if got := Assign(reversed); !reflect.DeepEqual(got, want) {
		t.Fatalf("reversed input: got %v, want %v", got, want)
	}
}

func TestAssignSkipsSuffixAlreadyTaken(t *testing.T) {
	for _, realMinute := range []int{0, 5, 10} {
		items := []Item{
			item("1", "cat.jpg", 1),
			item("2", "cat.jpg", 2),
			item("3", "cat (2).jpg", realMinute),
		}
		want := map[string]string{"1": "cat.jpg", "2": "cat (3).jpg", "3": "cat (2).jpg"}
		if got := Assign(items); !reflect.DeepEqual(got, want) {
			t.Fatalf("real file at minute %d: got %v, want %v", realMinute, got, want)
		}
	}
}

func TestAssignReplacesSlash(t *testing.T) {
	got := Assign([]Item{item("1", "a/b.png", 0)})
	if got["1"] != "a／b.png" {
		t.Fatalf("got %q", got["1"])
	}
}

func TestAssignNameWithoutExtension(t *testing.T) {
	got := Assign([]Item{item("1", "memo", 0), item("2", "memo", 1)})
	want := map[string]string{"1": "memo", "2": "memo (2)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAssignFolderAndFileShareNamespace(t *testing.T) {
	got := Assign([]Item{item("file", "x", 1), item("folder", "x", 0)})
	want := map[string]string{"folder": "x", "file": "x (2)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAssignBreaksCreationTimeTiesByID(t *testing.T) {
	got := Assign([]Item{item("b", "a.txt", 0), item("a", "a.txt", 0)})
	want := map[string]string{"a": "a.txt", "b": "a (2).txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
