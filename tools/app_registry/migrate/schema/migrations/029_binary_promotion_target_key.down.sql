UPDATE promotion p
SET target_key = 'binary:' || a.domain || '-' || a.name
FROM artifact art
JOIN app a ON a.app_id = art.app_id
WHERE p.artifact_id = art.artifact_id
  AND art.kind = 'binary'
  AND p.target_key LIKE 'binary:%';
