CREATE ROLE course03_clickhouse_reader LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
GRANT USAGE ON SCHEMA course03_greening TO course03_clickhouse_reader;
GRANT SELECT (status, maintenance_type)
    ON course03_greening.work_orders TO course03_clickhouse_reader;
