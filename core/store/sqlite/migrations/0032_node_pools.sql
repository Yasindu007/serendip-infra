-- Spec 041: every install has the three built-in pools. A machine that runs
-- the control plane is in its pool by its role, so only workers are given
-- one: what they ran until now were apps.
INSERT INTO resources (id, kind, name, spec, status, resource_version, created_at, updated_at, unique_key)
SELECT * FROM (VALUES
    ('pool-control-plane', 'NodePool', 'control-plane', '{"role":"controlPlane"}', '{}', 1, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), 'control-plane'),
    ('pool-platform', 'NodePool', 'platform', '{"role":"platform"}', '{}', 1, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), 'platform'),
    ('pool-apps', 'NodePool', 'apps', '{"role":"apps","borrows":true}', '{}', 1, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), 'apps'))
WHERE NOT EXISTS (SELECT 1 FROM resources WHERE kind = 'NodePool');

UPDATE resources SET spec = json_set(spec, '$.pool', 'pool-apps')
WHERE kind = 'Node' AND json_extract(spec, '$.role') = 'worker' AND json_extract(spec, '$.pool') IS NULL;
