#!/bin/sh
# Creates the non-superuser application role so PostgreSQL row-level security applies to the app.
set -eu
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v app_password="$DF_APP_PASSWORD" <<'SQL'
CREATE ROLE droidfleet LOGIN PASSWORD :'app_password' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
GRANT ALL ON SCHEMA public TO droidfleet;
ALTER DATABASE droidfleet OWNER TO droidfleet;
SQL
