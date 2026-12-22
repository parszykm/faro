-- Local development database, owned by the migration role so it also owns
-- schema `public` (PostgreSQL 15+: public is owned by pg_database_owner).
-- Runs once, on first container init, after 01-roles.sql.
CREATE DATABASE faro OWNER app_migrator;
