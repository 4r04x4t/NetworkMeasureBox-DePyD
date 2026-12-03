package sqlite

import "errors"

var errUnknownTable = errors.New("sqlite: table not in the id list")
