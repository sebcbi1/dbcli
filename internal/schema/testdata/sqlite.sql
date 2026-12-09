CREATE TABLE parent (id integer PRIMARY KEY, name text NOT NULL DEFAULT 'x');
CREATE TABLE child (
  id integer NOT NULL,
  parent_id integer REFERENCES parent(id) ON DELETE CASCADE,
  UNIQUE (parent_id, id)
);
CREATE VIEW v AS SELECT id, name FROM parent;
CREATE TABLE "odd ""name""" (a int, "b c" text);
CREATE INDEX odd_a ON "odd ""name""" (a);
