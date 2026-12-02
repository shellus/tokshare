package poolread

import (
	"path/filepath"
	"testing"

	"tokshare/internal/model"
	"tokshare/internal/sqlitedb"
)

func TestAttributionSQLMatchesGoPredicates(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "attr.db")
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			provider TEXT NOT NULL,
			kind TEXT NOT NULL
		);
		CREATE TABLE events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			client TEXT NOT NULL,
			account_id INTEGER,
			account_confidence TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}

	providers := []model.Provider{model.ProviderGoogle, model.ProviderOpenAI, model.ProviderAnthropic}
	kinds := []model.AccountKind{model.AccountLogin, model.AccountAPI}
	clients := append([]model.Client{}, model.Clients...)
	clients = append(clients, model.Client("unknown-client"))
	confs := []model.Confidence{model.ConfidenceUnknown, model.ConfidenceManual, model.ConfidenceInferred, model.ConfidenceExact}

	type accRow struct {
		id       int64
		provider model.Provider
		kind     model.AccountKind
	}
	var accs []accRow
	for _, p := range providers {
		for _, k := range kinds {
			res, err := db.Exec(`INSERT INTO accounts (provider, kind) VALUES (?, ?)`, string(p), string(k))
			if err != nil {
				t.Fatal(err)
			}
			id, _ := res.LastInsertId()
			accs = append(accs, accRow{id: id, provider: p, kind: k})
		}
	}

	type caseExpect struct {
		id              int64
		desc            string
		wantValid       bool
		wantInvalidMan  bool
		wantEffUnknown  bool
		wantClientMatch bool
		hasAccount      bool
	}
	var cases []caseExpect

	// 1. 有账号的组合
	for _, c := range clients {
		for _, a := range accs {
			for _, conf := range confs {
				res, err := db.Exec(`INSERT INTO events (client, account_id, account_confidence) VALUES (?, ?, ?)`,
					string(c), a.id, string(conf))
				if err != nil {
					t.Fatal(err)
				}
				id, _ := res.LastInsertId()
				valid := IsValidEventAttribution(c, true, conf, a.provider, a.kind)
				match := c.AcceptsAccount(a.provider, a.kind)
				if (AssignmentInvalidReason(c, a.provider, a.kind) == "") != match {
					t.Fatalf("AssignmentInvalidReason mismatch for (%s, %s, %s)", c, a.provider, a.kind)
				}
				cases = append(cases, caseExpect{
					id:              id,
					desc:            string(c) + "/" + string(a.provider) + "/" + string(a.kind) + "/" + string(conf),
					wantValid:       valid,
					wantInvalidMan:  conf == model.ConfidenceManual && !match,
					wantEffUnknown:  !valid,
					wantClientMatch: match,
					hasAccount:      true,
				})
			}
		}
	}

	// 2. 无账号（account_id IS NULL）的组合
	for _, c := range clients {
		for _, conf := range confs {
			res, err := db.Exec(`INSERT INTO events (client, account_id, account_confidence) VALUES (?, NULL, ?)`,
				string(c), string(conf))
			if err != nil {
				t.Fatal(err)
			}
			id, _ := res.LastInsertId()
			valid := IsValidEventAttribution(c, false, conf, "", "")
			cases = append(cases, caseExpect{
				id:              id,
				desc:            string(c) + "/NULL/" + string(conf),
				wantValid:       valid,
				wantInvalidMan:  false,
				wantEffUnknown:  !valid,
				wantClientMatch: false,
				hasAccount:      false,
			})
		}
	}

	q := `
		SELECT e.id,
			CASE WHEN ` + ValidEventAttributionSQL("e", "a") + ` THEN 1 ELSE 0 END,
			CASE WHEN ` + InvalidManualEventSQL("e", "a") + ` THEN 1 ELSE 0 END,
			CASE WHEN ` + EffectiveUnknownEventSQL("e", "a") + ` THEN 1 ELSE 0 END,
			CASE WHEN ` + ClientAccountMatchSQL("e.client", "a.provider", "a.kind") + ` THEN 1 ELSE 0 END
		FROM events e
		LEFT JOIN accounts a ON a.id = e.account_id
		ORDER BY e.id ASC
	`
	rows, err := db.Query(q)
	if err != nil {
		t.Fatalf("query failed: %v\nSQL:\n%s", err, q)
	}
	defer rows.Close()

	idx := 0
	for rows.Next() {
		var id int64
		var gotValid, gotInvMan, gotEffUnk, gotMatch int
		if err := rows.Scan(&id, &gotValid, &gotInvMan, &gotEffUnk, &gotMatch); err != nil {
			t.Fatal(err)
		}
		tc := cases[idx]
		idx++
		if tc.id != id {
			t.Fatalf("id mismatch: got %d want %d", id, tc.id)
		}
		if (gotValid == 1) != tc.wantValid {
			t.Fatalf("[%s] ValidEventAttributionSQL = %v, want %v", tc.desc, gotValid == 1, tc.wantValid)
		}
		if (gotInvMan == 1) != tc.wantInvalidMan {
			t.Fatalf("[%s] InvalidManualEventSQL = %v, want %v", tc.desc, gotInvMan == 1, tc.wantInvalidMan)
		}
		if (gotEffUnk == 1) != tc.wantEffUnknown {
			t.Fatalf("[%s] EffectiveUnknownEventSQL = %v, want %v", tc.desc, gotEffUnk == 1, tc.wantEffUnknown)
		}
		if (gotMatch == 1) != tc.wantClientMatch {
			t.Fatalf("[%s] ClientAccountMatchSQL = %v, want %v", tc.desc, gotMatch == 1, tc.wantClientMatch)
		}
		// ValidEventAttributionSQL 与 EffectiveUnknownEventSQL 必须严格互补
		if gotValid == gotEffUnk {
			t.Fatalf("[%s] ValidEventAttributionSQL (%d) and EffectiveUnknownEventSQL (%d) must be exact complements",
				tc.desc, gotValid, gotEffUnk)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if idx != len(cases) {
		t.Fatalf("scanned %d rows, want %d", idx, len(cases))
	}
}
