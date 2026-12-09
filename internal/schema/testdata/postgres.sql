CREATE TABLE parent (id integer PRIMARY KEY, name text NOT NULL DEFAULT 'x');
CREATE TABLE child (
  id integer NOT NULL,
  parent_id integer REFERENCES parent(id) ON DELETE CASCADE,
  UNIQUE (parent_id, id)
);
CREATE VIEW v AS SELECT id, name FROM parent;
CREATE MATERIALIZED VIEW mv AS SELECT id FROM parent;
CREATE SCHEMA other;
CREATE TABLE dup (a int);
CREATE TABLE other.dup (b varchar(40));
CREATE INDEX dup_expr ON other.dup (lower(b)) INCLUDE (b);
