\set password `cat "$PASSWORD_FILE"`

-- Another owner in the configuration renames the role, so its tables and rights go along.
SELECT format('ALTER ROLE %I RENAME TO %I', pg_get_userbyid(datdba), :'role') FROM pg_database
WHERE datname = :'database' AND pg_get_userbyid(datdba) <> 'postgres'
  AND NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'role') \gexec

SELECT format('CREATE ROLE %I', :'role')
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'role') \gexec

ALTER ROLE :"role" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS
  CONNECTION LIMIT :connection_limit PASSWORD :'password';

