-- The two workers' rows (docs of both modules: "Provision the first worker"): a worker is authorised by its registration TOKEN, whose bcrypt hash lives in boxes.token_hash; the certificate is only
-- transport. The ids and hashes come from the environment of the psql process (\getenv): the hash is not a secret you can use, but it is not put on a command line either. The owner of a box is the
-- reserved system user that platform_0001 creates (the workers belong to the platform, not to a customer). Idempotent: running it again re-activates the row and puts the hash in it. Run by deploy/setup.sh
-- as the migrating role, after the migrations of modules 2 and 3.
\getenv m2_id M2_WORKER_ID
\getenv m2_hash M2_WORKER_TOKEN_HASH
\getenv m3_id M3_WORKER_ID
\getenv m3_hash M3_WORKER_TOKEN_HASH
\if :{?m2_id}
\if :{?m2_hash}
\if :{?m3_id}
\if :{?m3_hash}
\else
  \echo 'a worker id or token hash is not set'
  \quit 3
\endif
\endif
\endif
\endif
INSERT INTO send_managed.boxes (id, user_id, token_hash, status)
VALUES (:'m2_id', '00000000-0000-0000-0000-000000000000', :'m2_hash', 'active')
ON CONFLICT (id) DO UPDATE SET token_hash = EXCLUDED.token_hash, status = 'active';
INSERT INTO send_byo.boxes (id, user_id, token_hash, status)
VALUES (:'m3_id', '00000000-0000-0000-0000-000000000000', :'m3_hash', 'active')
ON CONFLICT (id) DO UPDATE SET token_hash = EXCLUDED.token_hash, status = 'active';
SELECT 'send_managed.boxes active: ' || count(*) FROM send_managed.boxes WHERE id = :'m2_id' AND status = 'active' AND token_hash IS NOT NULL;
SELECT 'send_byo.boxes active: ' || count(*) FROM send_byo.boxes WHERE id = :'m3_id' AND status = 'active' AND token_hash IS NOT NULL;
