-- Job payloads are only ever read whole, by the worker that runs the job. Stored as jsonb, Postgres parsed
-- every one on insert (once per ingested event, several KB each) and rendered it back to text when the job
-- was claimed: a large share of the database's CPU under load. Stored as bytes, it does neither.
ALTER TABLE jobs ALTER COLUMN payload DROP DEFAULT;
ALTER TABLE jobs ALTER COLUMN payload TYPE bytea USING convert_to(payload::text, 'UTF8');
ALTER TABLE jobs ALTER COLUMN payload SET DEFAULT convert_to('{}', 'UTF8');
