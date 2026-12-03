-- API tokens can be limited to what they're for (scopes) and expire. NULL scopes: everything the token's
-- role allows (tokens made before scopes existed). NULL expires_at: never.
ALTER TABLE api_tokens ADD COLUMN scopes text[], ADD COLUMN expires_at timestamptz;
