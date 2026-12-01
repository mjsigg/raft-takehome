-- +goose Up
-- Whether a saved place's opening hours have been asked for. A place with none listed is
-- checked; one saved before hours were requested is not, and is looked up again.
ALTER TABLE found_places ADD COLUMN hours_checked BOOLEAN NOT NULL DEFAULT false;
-- Shop scan results are saved with whatever hours they carried, so they count as checked.
UPDATE found_places SET hours_checked = true WHERE origin = 'shop_scan' OR opening_hours <> '';

-- +goose Down
ALTER TABLE found_places DROP COLUMN hours_checked;
