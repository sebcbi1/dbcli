CREATE TABLE parent (id integer PRIMARY KEY, name varchar(40) NOT NULL DEFAULT 'x');
CREATE TABLE child (
  id integer NOT NULL,
  parent_id integer,
  UNIQUE (parent_id, id),
  CONSTRAINT child_parent FOREIGN KEY (parent_id) REFERENCES parent(id) ON DELETE CASCADE
);
CREATE VIEW v AS SELECT id, name FROM parent;
