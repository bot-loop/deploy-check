package runid

import "testing"

func TestNew(t *testing.T) {
	seen := map[ID]bool{}
	for range 100 {
		id, err := New()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(string(id)); err != nil || seen[id] {
			t.Fatalf("id = %q, err = %v, seen = %v", id, err, seen[id])
		}
		seen[id] = true
	}
}

func TestDerive(t *testing.T) {
	if Derive("a", "bc") == Derive("ab", "c") {
		t.Error("값의 경계가 다르면 id가 달라야 함")
	}
	first, second := Derive("a", "bc"), Derive("a", "bc")
	if first != second {
		t.Error("같은 값은 같은 id여야 함")
	}
	// sha256("1:a2:bc")의 앞 8바이트
	if got := Derive("a", "bc"); got != "5310a58788781ab2" {
		t.Errorf("Derive = %q", got)
	}
}

func TestParse(t *testing.T) {
	if id, err := Parse("0123456789abcdef"); err != nil || id != "0123456789abcdef" {
		t.Fatalf("id = %q, err = %v", id, err)
	}
	for _, bad := range []string{"", "0123456789abcde", "0123456789abcdef00", "0123456789ABCDEF", "0123456789abcdeg"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q)가 통과함", bad)
		}
	}
}
