-- +goose Up
-- Mobile handoff tickets keep the QR-generation snapshot as their business
-- weight. Their records and ticket sources are distinct from factory D12
-- collection and manual entry.
ALTER TABLE wb_weigh_record DROP CONSTRAINT IF EXISTS ck_wb_weigh_record_source;
ALTER TABLE wb_weigh_record ADD CONSTRAINT ck_wb_weigh_record_source
  CHECK (source IN ('collected','manual','mobile_locked'));

ALTER TABLE wb_ticket DROP CONSTRAINT IF EXISTS wb_ticket_gross_source_check;
ALTER TABLE wb_ticket DROP CONSTRAINT IF EXISTS wb_ticket_tare_source_check;
ALTER TABLE wb_ticket ADD CONSTRAINT wb_ticket_gross_source_check
  CHECK (gross_source IN ('collected','manual','mobile_locked'));
ALTER TABLE wb_ticket ADD CONSTRAINT wb_ticket_tare_source_check
  CHECK (tare_source IN ('collected','manual','mobile_locked'));

-- +goose Down
ALTER TABLE wb_ticket DROP CONSTRAINT IF EXISTS wb_ticket_gross_source_check;
ALTER TABLE wb_ticket DROP CONSTRAINT IF EXISTS wb_ticket_tare_source_check;
ALTER TABLE wb_ticket ADD CONSTRAINT wb_ticket_gross_source_check
  CHECK (gross_source IN ('collected','manual'));
ALTER TABLE wb_ticket ADD CONSTRAINT wb_ticket_tare_source_check
  CHECK (tare_source IN ('collected','manual'));

ALTER TABLE wb_weigh_record DROP CONSTRAINT IF EXISTS ck_wb_weigh_record_source;
ALTER TABLE wb_weigh_record ADD CONSTRAINT ck_wb_weigh_record_source
  CHECK (source IN ('collected','manual'));
