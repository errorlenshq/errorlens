package api_test

import "testing"

func TestSessionsListRevokeAndPasswordChange(t *testing.T) {
	_, newClient := newEnv(t)
	laptop := setupOwner(t, newClient)
	login := func() *client {
		c := newClient()
		mustDo(t, c, 204, "POST", "/api/0/auth/login", map[string]string{"email": "owner@example.com", "password": pw})
		return c
	}
	phone, tablet := login(), login()

	_, _, list := laptop.do("GET", "/api/0/auth/sessions", nil)
	if len(list) != 3 {
		t.Fatalf("sessions = %v", list)
	}
	var current int
	var phoneID string
	_, _, phoneView := phone.do("GET", "/api/0/auth/sessions", nil)
	for _, s := range phoneView {
		if s.(map[string]any)["current"] == true {
			current++
			phoneID = s.(map[string]any)["id"].(string)
		}
	}
	if current != 1 || len(phoneID) != 16 {
		t.Fatalf("current session marking: %v", phoneView)
	}

	// Sign the phone out from the laptop.
	mustDo(t, laptop, 204, "DELETE", "/api/0/auth/sessions/"+phoneID, nil)
	if code, _, _ := phone.do("GET", "/api/0/auth/me", nil); code != 401 {
		t.Fatalf("revoked session still works: %d", code)
	}
	if code, _, _ := laptop.do("DELETE", "/api/0/auth/sessions/"+phoneID, nil); code != 404 {
		t.Fatalf("revoking twice = %d", code)
	}
	if code, _, _ := laptop.do("DELETE", "/api/0/auth/sessions/not-a-session-id", nil); code != 404 {
		t.Fatalf("bad id = %d", code)
	}

	// Another user can't see or revoke these sessions.
	_, inv, _ := laptop.do("POST", "/api/0/organizations/acme/members", map[string]string{"email": "dev@example.com", "role": "admin"})
	link := inv["link"].(string)
	dev := newClient()
	mustDo(t, dev, 200, "POST", "/api/0/invitations/"+link[len(link)-43:]+"/accept", map[string]string{"name": "Dev", "password": pw})
	_, _, devList := dev.do("GET", "/api/0/auth/sessions", nil)
	if len(devList) != 1 {
		t.Fatalf("dev sees others' sessions: %v", devList)
	}
	_, _, mine := laptop.do("GET", "/api/0/auth/sessions", nil)
	for _, s := range mine {
		if id := s.(map[string]any)["id"].(string); s.(map[string]any)["current"] != true {
			if code, _, _ := dev.do("DELETE", "/api/0/auth/sessions/"+id, nil); code != 404 {
				t.Fatalf("dev revoked owner's session: %d", code)
			}
		}
	}
	if code, _, _ := tablet.do("GET", "/api/0/auth/me", nil); code != 200 {
		t.Fatalf("tablet signed out by someone else: %d", code)
	}

	// Changing the password signs out everywhere else, not here.
	mustDo(t, laptop, 204, "POST", "/api/0/auth/password", map[string]string{"currentPassword": pw, "newPassword": pw + " v2"})
	if code, _, _ := tablet.do("GET", "/api/0/auth/me", nil); code != 401 {
		t.Fatalf("other session survived a password change: %d", code)
	}
	if code, _, _ := laptop.do("GET", "/api/0/auth/me", nil); code != 200 {
		t.Fatalf("the session that changed the password was signed out: %d", code)
	}

	// Sign out of all other sessions.
	l2 := newClient()
	mustDo(t, l2, 204, "POST", "/api/0/auth/login", map[string]string{"email": "owner@example.com", "password": pw + " v2"})
	mustDo(t, laptop, 204, "DELETE", "/api/0/auth/sessions", nil)
	if code, _, _ := l2.do("GET", "/api/0/auth/me", nil); code != 401 {
		t.Fatalf("revoke-others left a session: %d", code)
	}
	if code, _, _ := laptop.do("GET", "/api/0/auth/me", nil); code != 200 {
		t.Fatalf("revoke-others signed out this session: %d", code)
	}
}
