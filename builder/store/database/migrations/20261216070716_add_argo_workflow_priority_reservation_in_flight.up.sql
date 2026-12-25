SET statement_timeout = 0;

--bun:split

-- True while the priority operation that created a reservation is still in
-- flight. An in-flight creation reservation protects its tier independently of
-- the workflow status and keeps reconciliation from marking the workflow
-- terminal until the request settles. Once the outcome is unknown the flag is
-- cleared and the next terminal transition removes the reservation.
ALTER TABLE argo_workflow_priority_reservations ADD COLUMN IF NOT EXISTS in_flight BOOLEAN NOT NULL DEFAULT FALSE;
