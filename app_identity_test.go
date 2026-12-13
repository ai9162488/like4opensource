package main

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"

	"like4likes-tool/internal/engine"
	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/vault"
)

// A digit field in front of a token is only a guess at the account id: it
// is never saved as the id nor sent to like4likes. The id Facebook answers
// wins, and a cookie's c_user is trusted.
func TestGuessedUIDNeverTrusted(t *testing.T) {
	h := newHarness(t)
	h.who.ids[tok(1)] = fb.Identity{UID: "100090000000011", Name: "Real"}
	h.who.errs[tok(2)] = &net.OpError{Op: "dial", Err: errors.New("refused")}
	cookie := "c_user=100090000000033; xs=1%3Aab"
	h.who.errs[cookie] = &net.OpError{Op: "dial", Err: errors.New("refused")}
	text := strings.Join([]string{
		"100090000000099|" + tok(1), // Facebook says it is ...011
		"100090000000022|" + tok(2), // no answer: id unknown
		cookie,                      // no answer, but c_user is the id
	}, "\n")

	lines := h.app.PreviewImport(text, "auto", nil, proxyModeLine, "")
	if lines[0].UID != "100090000000011" || lines[1].UID != "" || lines[2].UID != "100090000000033" {
		t.Fatalf("preview ids %q %q %q", lines[0].UID, lines[1].UID, lines[2].UID)
	}
	if !strings.Contains(lines[1].Err, "not sent") {
		t.Errorf("unknown id line = %+v", lines[1])
	}

	sum, err := h.app.AddImported(text, "auto", nil, proxyModeLine, "")
	if err != nil || sum.Added != 3 {
		t.Fatalf("AddImported = %+v, %v", sum, err)
	}
	if got := strings.Join(h.api.sent(), ","); got != "100090000000011,100090000000033" {
		t.Errorf("sent %q", got)
	}
	accs := h.accounts(t)
	for _, guessed := range []string{"100090000000099", "100090000000022"} {
		if _, ok := accs[guessed]; ok {
			t.Errorf("guessed id %s saved", guessed)
		}
	}
	if _, ok := accs[placeholderUID(tok(2))]; !ok {
		t.Errorf("unknown id not kept as a placeholder: %v", accs)
	}

	// A guessed id in front of a saved account's id is not "already added".
	h.save(t, vault.Account{UID: "100090000000044", Login: fb.LoginToken, Secret: tok(9), Enabled: true})
	h.who.ids[tok(4)] = fb.Identity{UID: "100090000000045", Name: "New"}
	pl := h.app.PreviewImport("100090000000044|"+tok(4), "auto", nil, proxyModeLine, "")
	if pl[0].Result != resultReady || pl[0].UID != "100090000000045" {
		t.Errorf("guessed id matched a saved account: %+v", pl[0])
	}
}

// A saved account whose login now answers as another Facebook account is
// stopped in the Wrong account state: never sent, never started, and its
// name is not replaced. A matching login fixes it.
func TestRecheckWrongAccount(t *testing.T) {
	h := newHarness(t)
	h.save(t,
		vault.Account{UID: "1001", Name: "Mine", Login: fb.LoginToken, Secret: tok(1), Enabled: true, State: engine.NotAccepted},
	)
	h.who.ids[tok(1)] = fb.Identity{UID: "1009", Name: "Someone else"}
	h.eng.setSnap(engine.AccountStatus{UID: "1001", State: engine.Waiting})
	h.app.recheck([]string{"1001"}, true)

	a := h.accounts(t)["1001"]
	if a.State != engine.WrongAccount || !strings.Contains(a.StateNote, "UID 1009") || a.Name != "Mine" {
		t.Fatalf("after re-check %+v", a)
	}
	if len(h.api.sent()) != 0 {
		t.Errorf("sent %v", h.api.sent())
	}
	if len(h.eng.stopped) != 1 || h.eng.stopped[0][0] != "1001" {
		t.Errorf("running account not stopped: %v", h.eng.stopped)
	}
	h.eng.setSnap()
	h.app.RunAll()
	h.app.StartAccounts([]string{"1001"})
	if s := h.eng.startedUIDs(); len(s) != 0 {
		t.Errorf("wrong account started: %v", s)
	}

	// Pasting this account's own login clears the state and starts it. A
	// digit field in front of the token is a guess and is not compared.
	h.who.ids[tok(2)] = fb.Identity{UID: "1001", Name: "Mine again"}
	if err := h.app.UpdateSecret("1001", "4242424242|"+tok(2)); err != nil {
		t.Fatal(err)
	}
	a = h.accounts(t)["1001"]
	if a.State != "" || a.Secret != tok(2) {
		t.Errorf("after UpdateSecret %+v", a)
	}
	if s := h.eng.startedUIDs(); len(s) != 1 || s[0] != "1001" {
		t.Errorf("started %v", s)
	}
	// A cookie whose c_user is another account is refused before any check.
	if err := h.app.UpdateSecret("1001", "c_user=1009999; xs=1%3Aab"); err == nil {
		t.Error("cookie of another account accepted")
	}
}

// A token pasted with its browser cookie (uid|password|cookie|token|) keeps
// the cookie: the login check sends it, it is saved with the account, the
// account's worker uses it, and it is never shown.
func TestTokenKeepsSessionCookie(t *testing.T) {
	h := newHarness(t)
	const uid = "100090000000001"
	cookie := "c_user=" + uid + "; xs=38%3Asecretxs; datr=abcdef"
	h.who.ids[tok(1)] = fb.Identity{UID: uid, Name: "Ana"}
	sum, err := h.app.AddImported(uid+"|pw|"+cookie+"|"+tok(1)+"|", "auto", nil, proxyModeLine, "")
	if err != nil || sum.Added != 1 {
		t.Fatalf("AddImported = %+v, %v", sum, err)
	}
	if got := h.who.cookies[tok(1)]; got != cookie {
		t.Errorf("login check sent cookie %q", got)
	}
	acc := h.accounts(t)[uid]
	if acc.Login != fb.LoginToken || acc.Secret != tok(1) || acc.Cookie != cookie {
		t.Fatalf("saved %+v", acc)
	}
	if s, ok := engine.NewWorker(acc).(*fb.Session); !ok || s.Cookie != cookie || s.Token != tok(1) {
		t.Fatalf("worker %#v", engine.NewWorker(acc))
	}
	b, err := json.Marshal(h.app.State())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secretxs") || strings.Contains(string(b), tok(1)) {
		t.Errorf("state shows the login: %s", b)
	}

	// A cookie login stores its cookie once (in Secret).
	ck := "c_user=100090000000002; xs=2%3Ab"
	h.who.ids[ck] = fb.Identity{UID: "100090000000002", Name: "Ben"}
	if _, err := h.app.AddImported(ck, "auto", nil, proxyModeLine, ""); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)["100090000000002"]; a.Login != fb.LoginCookie || a.Secret != ck || a.Cookie != "" {
		t.Errorf("cookie account %+v", a)
	}
}

// UpdateSecret: a token pasted with a cookie stores both; a bare token keeps
// the old cookie only when it is the account's own; a cookie login drops the
// session cookie.
func TestUpdateSecretCookie(t *testing.T) {
	h := newHarness(t)
	const uid = "100090000000001"
	own := "c_user=" + uid + "; xs=1%3Aold"
	other := "c_user=100090000000777; xs=1%3Aother"
	for i := 1; i <= 5; i++ {
		h.who.ids[tok(i)] = fb.Identity{UID: uid, Name: "Ana"}
	}

	h.save(t, vault.Account{UID: uid, Name: "Ana", Login: fb.LoginToken, Secret: tok(1), Cookie: own, Enabled: true, State: engine.TokenExpired})
	if err := h.app.UpdateSecret(uid, tok(2)); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)[uid]; a.Secret != tok(2) || a.Cookie != own || a.State != "" {
		t.Errorf("bare token, own cookie: %+v", a)
	}
	if got := h.who.cookies[tok(2)]; got != own {
		t.Errorf("check of a bare token sent cookie %q", got)
	}

	h.save(t, vault.Account{UID: uid, Name: "Ana", Login: fb.LoginToken, Secret: tok(1), Cookie: other, Enabled: true})
	if err := h.app.UpdateSecret(uid, tok(3)); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)[uid]; a.Secret != tok(3) || a.Cookie != "" {
		t.Errorf("bare token, foreign cookie kept: %+v", a)
	}
	if got := h.who.cookies[tok(3)]; got != "" {
		t.Errorf("foreign cookie sent: %q", got)
	}

	fresh := "c_user=" + uid + "; xs=1%3Afresh"
	if err := h.app.UpdateSecret(uid, fresh+"|"+tok(4)); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)[uid]; a.Login != fb.LoginToken || a.Secret != tok(4) || a.Cookie != fresh {
		t.Errorf("token with cookie: %+v", a)
	}

	// An old cookie login's cookie is its own: a bare token keeps it.
	h.save(t, vault.Account{UID: uid, Name: "Ana", Login: fb.LoginCookie, Secret: own, Enabled: true})
	if err := h.app.UpdateSecret(uid, tok(5)); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)[uid]; a.Login != fb.LoginToken || a.Secret != tok(5) || a.Cookie != own {
		t.Errorf("cookie login to token: %+v", a)
	}

	h.who.ids[fresh] = fb.Identity{UID: uid, Name: "Ana"}
	if err := h.app.UpdateSecret(uid, fresh); err != nil {
		t.Fatal(err)
	}
	if a := h.accounts(t)[uid]; a.Login != fb.LoginCookie || a.Secret != fresh || a.Cookie != "" {
		t.Errorf("cookie paste: %+v", a)
	}
}
