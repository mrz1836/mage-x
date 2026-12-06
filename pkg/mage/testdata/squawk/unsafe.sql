-- add index and change a type
CREATE INDEX widgets_name_idx ON widgets (name);

ALTER TABLE widgets ALTER COLUMN name TYPE varchar(255);
