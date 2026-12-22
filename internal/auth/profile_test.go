package auth

import (
	"strings"
	"testing"
)

func TestProfilePatch(t *testing.T) {
	for _, body := range []string{`{}`, `{"display_name":"  "}`, `{"avatar_url":"bad"}`, `{"id":2,"bio":"x"}`, `{"bio":""}{}`, `{"display_name":"` + strings.Repeat("x", 101) + `"}`, `{"bio":"` + strings.Repeat("ក", 501) + `"}`} {
		var p profilePatch
		if p.decode(strings.NewReader(body)) {
			t.Errorf("accepted %s", body)
		}
	}
	var p profilePatch
	if !p.decode(strings.NewReader(`{"display_name":"  Jay  ","bio":" "}`)) || *p.Name != "Jay" || *p.Bio != "" {
		t.Fatal("trim and clear")
	}
	var b profilePatch
	if !b.decode(strings.NewReader(`{"bio":"`+strings.Repeat("ក", 500)+`"}`)) || b.Name != nil {
		t.Fatal("partial Unicode profile")
	}
}
