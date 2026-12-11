package store_test

import "database/sql"

func sqlNamed(n string, v any) sql.NamedArg { return sql.Named(n, v) }
