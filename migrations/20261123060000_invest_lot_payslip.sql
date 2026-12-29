-- RSU / ESPP cost basis from payslips (roadmap T25): an acquisition lot of a depot transfer may come
-- from a payslip's geldwerter Vorteil (the value taxed as wage, §19 EStG, is the shares' cost basis).
-- source_payslip_id names that payslip (payroll's table; no FK across modules, §9.7). invest also
-- records the link in evidence_links (payslip → broker_event, role cost_basis, manual, private: a
-- payslip is personal data). The column itself sits on a row with the account's visibility, so on a
-- shared depot RLS lets the spouse's session read the bare id: the API shows it to the lot's owner
-- only and no other reader selects it (the id names no content; the payslip row stays private).
-- broker_transfer_lots already has RLS (lh_enable_rls).
-- +goose Up
ALTER TABLE broker_transfer_lots ADD COLUMN source_payslip_id uuid;

-- +goose Down
ALTER TABLE broker_transfer_lots DROP COLUMN source_payslip_id;
