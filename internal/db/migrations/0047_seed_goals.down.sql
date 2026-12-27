DROP TRIGGER seed_selection_restage ON publication_intents;
DROP TRIGGER seed_selection_archive ON publication_intent_archives;
DROP TRIGGER seed_selection_drive ON publication_intents;
DROP TRIGGER seed_selection_local ON downloads;
DROP FUNCTION seed_selection_changed();
DROP TABLE seed_selection_fences;
DROP TABLE seed_goals;
