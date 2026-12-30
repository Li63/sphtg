-- Credential validity no longer depends on the network route that originally
-- produced it. Current requests select an egress from the tenant policy.
ALTER TABLE `platform_accounts`
  DROP COLUMN `credential_egress_verified_at`,
  DROP COLUMN `credential_proxy_id`,
  DROP COLUMN `credential_egress_mode`;

-- Keep locked_egress/locked_proxy_id: they describe the immutable route of an
-- active desktop browser session and are still required by its tunnel.
ALTER TABLE `desktop_login_sessions`
  DROP COLUMN `route_source`,
  DROP COLUMN `validation_proxy_id`,
  DROP COLUMN `validation_egress`;
