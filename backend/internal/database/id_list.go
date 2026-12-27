package database

import (
	"encoding/json"

	"gorm.io/gorm"
)

// IDList is the right hand side of an IN ? predicate. Large selections
// must not allocate one SQLite bind variable per ID. A subquery preserves
// the scope even inside an OR or when sorting the whole result before paging.
func IDList(ids []uint) any {
	if len(ids) <= 800 {
		return ids
	}
	data, _ := json.Marshal(ids)
	return gorm.Expr("(SELECT value FROM json_each(?))", string(data))
}
