-- Migration 034: delete every agent and export grant consented before these
-- got their own login client. A grant row does not record its client, so all
-- are removed; each user consents again in the web UI. API tokens and agent
-- credentials are already read-only by migration 033's column default.

DELETE FROM grpcauth_delegated_grant;
