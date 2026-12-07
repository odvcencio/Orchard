-- name: CreateWebhook :one
INSERT INTO repo_webhooks (repo_id, url, secret, events_csv, active, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, created_at, updated_at;

-- name: GetWebhook :one
SELECT id, repo_id, url, secret, events_csv, active, created_at, updated_at
FROM repo_webhooks
WHERE repo_id = $1 AND id = $2 AND tenant_id = $3;

-- name: ListWebhooksPage :many
SELECT id, repo_id, url, secret, events_csv, active, created_at, updated_at
FROM repo_webhooks
WHERE repo_id = $1 AND tenant_id = $2
ORDER BY id DESC
LIMIT $3 OFFSET $4;

-- name: DeleteWebhook :exec
DELETE FROM repo_webhooks
WHERE repo_id = $1 AND id = $2 AND tenant_id = $3;

-- name: CreateWebhookDelivery :one
INSERT INTO webhook_deliveries (
    repo_id, webhook_id, event, delivery_uid, attempt, status_code, success,
    error, request_body, response_body, duration_ms, redelivery_of_id, tenant_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING id, created_at;

-- name: GetWebhookDelivery :one
SELECT id, repo_id, webhook_id, event, delivery_uid, attempt, status_code, success,
       error, request_body, response_body, duration_ms, redelivery_of_id, created_at
FROM webhook_deliveries
WHERE repo_id = $1 AND webhook_id = $2 AND id = $3 AND tenant_id = $4;

-- name: ListWebhookDeliveriesPage :many
SELECT id, repo_id, webhook_id, event, delivery_uid, attempt, status_code, success,
       error, request_body, response_body, duration_ms, redelivery_of_id, created_at
FROM webhook_deliveries
WHERE repo_id = $1 AND webhook_id = $2 AND tenant_id = $3
ORDER BY id DESC
LIMIT $4 OFFSET $5;
