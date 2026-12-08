-- +goose Up
-- The judged sample and the verdict's label, kept with the retained record so a
-- restored infraction expands to the same text it was judged on instead of an
-- empty panel. The sample is the same 8 KiB the live row carries, and it is
-- kept out of the stats payload exactly as before; the database is what makes it
-- survive a restart. An empty value is a verdict recorded before this migration
-- or one whose sample was empty.
ALTER TABLE request_records
	ADD COLUMN guard_text TEXT NOT NULL DEFAULT '',
	ADD COLUMN guard_label TEXT NOT NULL DEFAULT '';
