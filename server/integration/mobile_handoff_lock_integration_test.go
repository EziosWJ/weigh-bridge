//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/EziosWJ/weighbridge/server/internal/app"
	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/weighing"
)

func TestPostgresMobileHandoffUsesLockedWeight(t *testing.T) {
	temporary := startPostgres(t)
	runMigrations(t, projectRoot(t), temporary.dsn)
	database := openTemporaryDatabase(t, temporary.dsn)
	defer database.Close()
	deps := testDependencies(t, database, t.TempDir())
	router, err := app.Build(testAPIConfig(), database, deps)
	if err != nil {
		t.Fatal(err)
	}
	adminToken := loginAdmin(t, router)
	ensureLocalSite(t, router, adminToken, 1, "SITE01", "原厂区", "SCALE01", "一号地磅", "integration-agent")

	var materialID, partyID int64
	if err := database.GORM.Raw(`INSERT INTO wb_material (code,name,create_by,update_by) VALUES ('M-MOBILE','酒糟',1,1) RETURNING id`).Scan(&materialID).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.GORM.Raw(`INSERT INTO wb_party (code,name,nature,is_customer,create_by,update_by) VALUES ('P-MOBILE','测试客户','enterprise',1,1,1) RETURNING id`).Scan(&partyID).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.GORM.Exec(`INSERT INTO wb_master_material_map (cloud_code,local_id) VALUES ('C-M-0006',?)`, materialID).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.GORM.Exec(`INSERT INTO wb_master_party_map (cloud_code,local_id) VALUES ('C-P-MOBILE',?)`, partyID).Error; err != nil {
		t.Fatal(err)
	}
	repo := weighing.NewRepository(database.GORM)
	ctx := context.Background()
	event := audit.Event{Metadata: audit.Metadata{ActorID: 0, ActorName: "手机测试"}}
	session, err := repo.ChangeSession(ctx, "SCALE01", "acquire", weighing.SessionInput{ClientID: "mobile-scanner", Reason: "mobile test"}, event)
	if err != nil {
		t.Fatal(err)
	}
	firstAt := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	secondAt := firstAt.Add(time.Hour)
	firstInput := weighing.MobileConfirmInput{
		ScaleCode: "SCALE01", ClientID: "mobile-scanner", Reason: "mobile test",
		SessionToken: session.SessionToken, RequestID: "mobile-1-first", HandoffID: 1,
		Business: weighing.BusinessInput{Plate: "晋A12345", Direction: "outbound", MaterialID: materialID, PartyID: partyID},
		Weight:   10000, WeighedAt: firstAt,
		Evidence:      weighing.JSON(`{"imageStatus":"complete","source":"mobile_scan"}`),
		PlateEvidence: weighing.JSON(`{"source":"manual","confirmedPlate":"晋A12345"}`),
	}
	first, err := repo.ConfirmMobileFirst(ctx, firstInput, event)
	if err != nil {
		t.Fatal(err)
	}
	if first.TaskID == 0 || first.RecordID == 0 {
		t.Fatalf("first result = %+v", first)
	}
	// A retry with new evidence must replay the same operation, not create a
	// second task or replace the locked weight.
	firstInput.Evidence = weighing.JSON(`{"imageStatus":"complete","source":"mobile_scan","retry":true}`)
	replayed, err := repo.ConfirmMobileFirst(ctx, firstInput, event)
	if err != nil || replayed.TaskID != first.TaskID || replayed.RecordID != first.RecordID {
		t.Fatalf("first replay = %+v, %v", replayed, err)
	}

	secondInput := weighing.MobileConfirmInput{
		ScaleCode: "SCALE01", ClientID: "mobile-scanner", Reason: "mobile test",
		SessionToken: session.SessionToken, RequestID: "mobile-1-second", HandoffID: 1,
		Weight: 32000, WeighedAt: secondAt,
		Evidence:      weighing.JSON(`{"imageStatus":"complete","source":"mobile_scan"}`),
		PlateEvidence: weighing.JSON(`{"source":"manual","confirmedPlate":"晋A12345"}`),
	}
	second, err := repo.ConfirmMobileSecond(ctx, first.TaskID, secondInput, event)
	if err != nil {
		t.Fatal(err)
	}
	task, err := repo.FindTask(ctx, first.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(task.Records) != 2 || task.Records[0].Weight != 10000 || task.Records[1].Weight != 32000 {
		t.Fatalf("task records = %+v", task.Records)
	}
	for _, record := range task.Records {
		if record.Source != "mobile_locked" {
			t.Fatalf("record source = %q", record.Source)
		}
	}
	ticket, err := repo.FindTicket(ctx, second.TicketID)
	if err != nil {
		t.Fatal(err)
	}
	if ticket.EntryType != "mobile_scan" || ticket.GrossSource != "mobile_locked" || ticket.TareSource != "mobile_locked" {
		t.Fatalf("ticket classification = entry %q sources %q/%q", ticket.EntryType, ticket.GrossSource, ticket.TareSource)
	}
	if ticket.OriginalGross != 32000 || ticket.OriginalTare != 10000 || ticket.FinalNet != 22000 || len(ticket.Basis) != 2 || ticket.Basis[0].Weight != 10000 || ticket.Basis[1].Weight != 32000 {
		t.Fatalf("ticket weights = %+v", ticket)
	}
}
