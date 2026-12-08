-- leading comment
CREATE FUNCTION add(a int, b int) RETURNS int AS $$ SELECT a + b; $$ LANGUAGE sql;
CREATE OR REPLACE FUNCTION f() RETURNS int LANGUAGE sql
BEGIN ATOMIC
  SELECT CASE WHEN true THEN 1 ELSE 2 END;
  SELECT 2;
END;
DO $body$ BEGIN RAISE NOTICE 'x;y'; END $body$;
SELECT $1, E'a\';b' /* c; /* nested; */ */ ;
BEGIN;
\dt public.*
SELECT 1 \gx
SELECT 2 \g out.txt
;
