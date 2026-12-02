-- org_keys holds each organization's (wrapped) data key. Only the system role reads it and the app role has
-- no grants; row-level security with no policy adds a second lock: the app role is denied even if a grant
-- is ever added by mistake.
ALTER TABLE org_keys ENABLE ROW LEVEL SECURITY;
