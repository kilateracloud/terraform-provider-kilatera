-- A dump has to hold every row, also of tables with row security.
ALTER ROLE :"role" BYPASSRLS;
ALTER ROLE :"role" SET default_transaction_read_only = on;
GRANT pg_read_all_data TO :"role";
