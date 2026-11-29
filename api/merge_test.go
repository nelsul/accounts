package main

import (
	"testing"
	"time"
)

var day = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func at(d int) time.Time { return day.AddDate(0, 0, d) }

func TestMergeSameEmailIsOnePersonAndGamesNightWins(t *testing.T) {
	gn := []SourceUser{{App: "gamesnight", Email: "Esther@Example.test", Name: "Esther", Handle: "esther", AvatarKey: "avatars/g/1.jpg", CreatedAt: at(5)}}
	cot := []SourceUser{{App: "cotinha", Email: "esther@example.test", Name: "Esther Vieira", Handle: "esther.vieira", AvatarKey: "avatars/c/2.webp", CreatedAt: at(1)}}
	plan := planMerge(gn, cot)
	if len(plan) != 1 {
		t.Fatalf("%d accounts, want 1", len(plan))
	}
	p := plan[0]
	if p.Email != "esther@example.test" || p.Name != "Esther" || p.Handle != "esther" {
		t.Fatalf("got %s %q @%s, want Games Night's name and @", p.Email, p.Name, p.Handle)
	}
	if p.Avatar == nil || p.Avatar.App != "gamesnight" {
		t.Fatalf("photo from %v, want Games Night's", p.Avatar)
	}
	if !p.CreatedAt.Equal(at(1)) {
		t.Fatalf("created %v, want the oldest date", p.CreatedAt)
	}
	if len(p.Notes) != 2 {
		t.Fatalf("notes %v, want the unused name and @", p.Notes)
	}
}

func TestMergeCotinhaFillsWhatIsMissing(t *testing.T) {
	gn := []SourceUser{{App: "gamesnight", Email: "lais@example.test", Name: "Laís", Handle: "", CreatedAt: at(3)}}
	cot := []SourceUser{{App: "cotinha", Email: "lais@example.test", Name: "Laís D", Handle: "laisdib", AvatarKey: "avatars/c/3.jpg", CreatedAt: at(2)}}
	p := planMerge(gn, cot)[0]
	if p.Name != "Laís" || p.Handle != "laisdib" || p.Avatar == nil || p.Avatar.App != "cotinha" {
		t.Fatalf("got %q @%s photo %v", p.Name, p.Handle, p.Avatar)
	}
}

func TestMergeKeepsPeopleOfOneApp(t *testing.T) {
	gn := []SourceUser{{App: "gamesnight", Email: "pat@example.test", Name: "Pat", Handle: "s2_pat", CreatedAt: at(4)}}
	cot := []SourceUser{{App: "cotinha", Email: "raul@example.test", Name: "Raul", Handle: "raul", CreatedAt: at(1)}}
	plan := planMerge(gn, cot)
	if len(plan) != 2 || plan[0].Email != "raul@example.test" || plan[1].Email != "pat@example.test" {
		t.Fatalf("plan %+v, want both people, oldest first", plan)
	}
	if plan[0].Avatar != nil {
		t.Fatal("nobody had a photo")
	}
}

func TestMergeSameHandleForTwoPeople(t *testing.T) {
	gn := []SourceUser{{App: "gamesnight", Email: "a@example.test", Name: "A", Handle: "lu", CreatedAt: at(2)}}
	cot := []SourceUser{{App: "cotinha", Email: "b@example.test", Name: "B", Handle: "LU", CreatedAt: at(1)}}
	plan := planMerge(gn, cot)
	var a, b PlannedAccount
	for _, p := range plan {
		if p.Email == "a@example.test" {
			a = p
		} else {
			b = p
		}
	}
	if a.Handle != "lu" || b.Handle != "" || len(b.Notes) != 1 {
		t.Fatalf("a @%s, b @%s %v: Games Night keeps the @", a.Handle, b.Handle, b.Notes)
	}
}

func TestMergeFriendsJoinsBothApps(t *testing.T) {
	gn := SourceLinks{
		Friends:  [][2]string{{"Ana@example.test", "bia@example.test"}},
		Requests: []SourceRequest{{From: "ana@example.test", To: "caio@example.test", CreatedAt: at(1)}},
	}
	cot := SourceLinks{
		Friends: [][2]string{{"bia@example.test", "ana@example.test"}, {"caio@example.test", "dani@example.test"}},
		Requests: []SourceRequest{
			{From: "ana@example.test", To: "bia@example.test", CreatedAt: at(2)},  // already friends in Games Night
			{From: "caio@example.test", To: "ana@example.test", CreatedAt: at(3)}, // asked back: friends
			{From: "dani@example.test", To: "ana@example.test", CreatedAt: at(4)},
		},
		Blocks: []SourceBlock{{Blocker: "bia@example.test", Blocked: "dani@example.test", Until: at(9)}},
	}
	p := planFriends(gn, cot)
	want := [][2]string{
		{"ana@example.test", "bia@example.test"},
		{"ana@example.test", "caio@example.test"},
		{"caio@example.test", "dani@example.test"},
	}
	if len(p.Friends) != len(want) {
		t.Fatalf("friends %v, want %v", p.Friends, want)
	}
	for i := range want {
		if p.Friends[i] != want[i] {
			t.Fatalf("friends %v, want %v", p.Friends, want)
		}
	}
	if len(p.Requests) != 1 || p.Requests[0].From != "dani@example.test" {
		t.Fatalf("requests %+v, want only dani → ana", p.Requests)
	}
	if len(p.Blocks) != 1 {
		t.Fatalf("blocks %+v", p.Blocks)
	}
}
