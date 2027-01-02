package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"
)

// tableRebuild describes a change SQLite's ALTER TABLE cannot make in place:
// dropping a column that carries a FOREIGN KEY or sits in a table-level UNIQUE
// constraint, relaxing a NOT NULL, changing a declared type, or redefining a
// column or a named table constraint. Each needs the table recreated.
type tableRebuild struct {
	table string
	// dropColumn, when set, is removed by the rebuild.
	dropColumn string
	// nullable lists columns whose NOT NULL is removed: along with dropColumn
	// when it is set, or on its own when it is not.
	nullable []string
	// datetime lists TEXT columns the rebuild re-declares as DATETIME.
	datetime []string
	// constraints maps the name of a table-level `CONSTRAINT name ...` to the
	// full definition that replaces it, starting with `CONSTRAINT name`.
	constraints map[string]string
	// columns maps a column to the full definition that replaces it, starting
	// with the column's name. It is for a CHECK added with its column, which
	// SQLite keeps inside the column's definition. A column is changed here or
	// through dropColumn, nullable and datetime, not both.
	columns map[string]string
}

var (
	notNullRE = regexp.MustCompile(`(?i)\s+NOT\s+NULL\b`)
	// textTypeRE matches a column definition whose declared type is TEXT,
	// capturing the name and the whitespace before the type.
	textTypeRE = regexp.MustCompile(`(?i)^(\S+\s+)TEXT\b`)
	// tableConstraintRE matches the keyword a table-level constraint starts
	// with, as opposed to a column definition, which starts with its name.
	tableConstraintRE = regexp.MustCompile(`(?i)^(CONSTRAINT|PRIMARY|UNIQUE|CHECK|FOREIGN)\b`)
	// droppableConstraintRE matches the constraint kinds that are removed along
	// with a column they cover. A CHECK is never dropped silently: losing one
	// would relax a rule nobody asked to relax.
	droppableConstraintRE = regexp.MustCompile(`(?i)^(CONSTRAINT\s+\S+\s+)?(UNIQUE|FOREIGN\s+KEY)\b`)
)

// withForeignKeysDisabled runs fn on one pinned connection with SQLite foreign
// key enforcement off, restoring the previous setting afterwards.
//
// A table rebuild drops the original table, and with enforcement on that DROP
// deletes every child row that references it through ON DELETE CASCADE. The
// pragma is a no-op inside an open transaction, so a caller that already opened
// one (gormigrate's UseTransaction) is refused up front, and the setting is
// read back rather than trusted in case one was opened some other way.
func withForeignKeysDisabled(db *gorm.DB, fn func(conn *gorm.DB) error) error {
	if _, inTransaction := db.Statement.ConnPool.(gorm.TxCommitter); inTransaction {
		return errors.New("this migration disables sqlite foreign_keys, which cannot change inside a transaction; " +
			"run it outside one (it manages its own)")
	}
	return db.Connection(func(conn *gorm.DB) error {
		enabled, err := foreignKeysEnabled(conn)
		if err != nil {
			return err
		}
		if !enabled {
			return fn(conn)
		}

		if err := conn.Exec(`PRAGMA foreign_keys = OFF`).Error; err != nil {
			return err
		}
		stillEnabled, err := foreignKeysEnabled(conn)
		if err != nil {
			return err
		}
		if stillEnabled {
			return errors.New(
				"sqlite foreign_keys could not be disabled, most likely because a transaction is already open; " +
					"this migration manages its own transaction and must run outside one",
			)
		}

		fnErr := fn(conn)
		restoreErr := conn.Exec(`PRAGMA foreign_keys = ON`).Error
		return errors.Join(fnErr, restoreErr)
	})
}

func foreignKeysEnabled(conn *gorm.DB) (bool, error) {
	var enabled int
	if err := conn.Raw(`PRAGMA foreign_keys`).Row().Scan(&enabled); err != nil {
		return false, err
	}
	return enabled == 1, nil
}

// assertForeignKeysHold fails when any row references a parent row that does
// not exist. Run it before committing work done with enforcement disabled.
func assertForeignKeysHold(tx *gorm.DB) error {
	rows, err := tx.Raw(`PRAGMA foreign_key_check`).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()

	if rows.Next() {
		var table string
		var rowID sql.NullInt64
		var parent string
		var fkIndex int
		if err := rows.Scan(&table, &rowID, &parent, &fkIndex); err != nil {
			return err
		}
		return fmt.Errorf("foreign key violation: a row in %s (rowid %d) references a missing row in %s",
			table, rowID.Int64, parent)
	}
	return rows.Err()
}

// rebuildTable recreates r.table without r.dropColumn, with r.nullable
// relaxed and with r.datetime declared DATETIME, following SQLite's documented procedure: create the new shape,
// copy the rows, drop the original, rename, and recreate its indexes.
//
// The new definition is derived from the table's own CREATE statement in
// sqlite_master, so every other column, default and CHECK comes across
// verbatim. Indexes that mention the dropped column must already be gone;
// the rebuild refuses rather than guessing what they should become.
//
// Must run inside a transaction on a connection with foreign keys disabled
// (see withForeignKeysDisabled). Changes the table already has are skipped,
// and a table that needs none is left alone, so the migration can be re-run.
func rebuildTable(tx *gorm.DB, r tableRebuild) error {
	r, err := pendingRebuild(tx, r)
	if err != nil {
		return err
	}
	if r.dropColumn == "" && len(r.datetime) == 0 && len(r.nullable) == 0 && len(r.constraints) == 0 && len(r.columns) == 0 {
		return nil
	}

	createSQL, err := tableCreateSQL(tx, r.table)
	if err != nil {
		return err
	}

	var triggerCount int64
	if err := tx.Raw(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND tbl_name = ?`, r.table,
	).Scan(&triggerCount).Error; err != nil {
		return err
	}
	if triggerCount > 0 {
		return fmt.Errorf("cannot rebuild %s: it has triggers, which the rebuild does not recreate", r.table)
	}

	indexSQL, err := tableIndexSQL(tx, r.table)
	if err != nil {
		return err
	}
	for _, stmt := range indexSQL {
		if r.dropColumn != "" && referencesIdentifier(stmt, r.dropColumn) {
			return fmt.Errorf("cannot rebuild %s: index still references %s: %s", r.table, r.dropColumn, stmt)
		}
	}

	items, suffix, err := splitCreateTable(createSQL)
	if err != nil {
		return fmt.Errorf("parse definition of %s: %w", r.table, err)
	}
	kept, err := rewriteTableItems(r, items)
	if err != nil {
		return err
	}

	columns, err := tableColumns(tx, r.table)
	if err != nil {
		return err
	}
	copied := make([]string, 0, len(columns))
	for _, column := range columns {
		if column != r.dropColumn {
			copied = append(copied, quoteIdentifier(column))
		}
	}
	columnList := strings.Join(copied, ", ")

	sequence, hasSequence, err := autoincrementSequence(tx, r.table)
	if err != nil {
		return err
	}

	scratch := r.table + "__rebuild"
	statements := []string{
		fmt.Sprintf("CREATE TABLE %s (\n\t%s\n)%s", quoteIdentifier(scratch), strings.Join(kept, ",\n\t"), suffix),
		fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s",
			quoteIdentifier(scratch), columnList, columnList, quoteIdentifier(r.table)),
		fmt.Sprintf("DROP TABLE %s", quoteIdentifier(r.table)),
		fmt.Sprintf("ALTER TABLE %s RENAME TO %s", quoteIdentifier(scratch), quoteIdentifier(r.table)),
	}
	statements = append(statements, indexSQL...)
	for _, stmt := range statements {
		if err := tx.Exec(stmt).Error; err != nil {
			return fmt.Errorf("rebuild %s: %w", r.table, err)
		}
	}

	// The copy only advances the counter to the highest surviving id. Keeping
	// the original value stops ids of deleted rows from being handed out again.
	if hasSequence {
		if err := tx.Exec(
			`UPDATE sqlite_sequence SET seq = ? WHERE name = ? AND seq < ?`,
			sequence, r.table, sequence,
		).Error; err != nil {
			return err
		}
	}
	return nil
}

func tableCreateSQL(tx *gorm.DB, table string) (string, error) {
	var createSQL string
	if err := tx.Raw(
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table,
	).Row().Scan(&createSQL); err != nil {
		return "", fmt.Errorf("read definition of %s: %w", table, err)
	}
	return createSQL, nil
}

// pendingRebuild returns r without the changes the table already has: a
// dropColumn that is gone (with the nullable changes that go with it),
// nullable columns that already allow NULL, datetime columns already declared
// DATETIME, and constraints and columns already defined as asked. A datetime column that
// is missing, or declared as anything but TEXT or DATETIME, is an error rather
// than something to guess about.
func pendingRebuild(tx *gorm.DB, r tableRebuild) (tableRebuild, error) {
	if len(r.constraints) > 0 {
		pending, err := pendingDefinitions(tx, r.table, r.constraints, "constraint", constraintName)
		if err != nil {
			return r, err
		}
		r.constraints = pending
	}
	if len(r.columns) > 0 {
		pending, err := pendingDefinitions(tx, r.table, r.columns, "column", columnName)
		if err != nil {
			return r, err
		}
		r.columns = pending
	}

	if r.dropColumn != "" {
		hasColumn, err := columnExists(tx, r.table, r.dropColumn)
		if err != nil {
			return r, err
		}
		if !hasColumn {
			r.dropColumn = ""
			r.nullable = nil
		}
	}
	if r.dropColumn == "" && len(r.nullable) > 0 {
		notNull, err := notNullColumns(tx, r.table)
		if err != nil {
			return r, err
		}
		pending := make([]string, 0, len(r.nullable))
		for _, column := range r.nullable {
			if notNull[column] {
				pending = append(pending, column)
			}
		}
		r.nullable = pending
	}

	if len(r.datetime) == 0 {
		return r, nil
	}
	declared, err := columnTypes(tx, r.table)
	if err != nil {
		return r, err
	}
	pending := make([]string, 0, len(r.datetime))
	for _, column := range r.datetime {
		columnType, ok := declared[column]
		if !ok {
			return r, fmt.Errorf("cannot rebuild %s: no column %s to declare DATETIME", r.table, column)
		}
		switch strings.ToUpper(columnType) {
		case "DATETIME":
			continue
		case "TEXT":
			pending = append(pending, column)
		default:
			return r, fmt.Errorf("cannot rebuild %s: column %s is declared %s, not TEXT", r.table, column, columnType)
		}
	}
	r.datetime = pending
	return r, nil
}

// pendingDefinitions returns the entries of wanted whose definition in the
// table differs from the one asked for, compared with whitespace collapsed.
// nameOf reads the name of a table item of the wanted kind. A name the table
// does not have is an error: the rebuild only redefines, it never adds.
func pendingDefinitions(
	tx *gorm.DB, table string, wanted map[string]string, kind string, nameOf func(item string) (string, bool),
) (map[string]string, error) {
	createSQL, err := tableCreateSQL(tx, table)
	if err != nil {
		return nil, err
	}
	items, _, err := splitCreateTable(createSQL)
	if err != nil {
		return nil, fmt.Errorf("parse definition of %s: %w", table, err)
	}
	current := make(map[string]string, len(items))
	for _, item := range items {
		if name, ok := nameOf(item); ok {
			current[name] = item
		}
	}
	pending := make(map[string]string, len(wanted))
	for name, definition := range wanted {
		existing, ok := current[name]
		if !ok {
			return nil, fmt.Errorf("cannot rebuild %s: no %s named %s", table, kind, name)
		}
		if collapseWhitespace(existing) != collapseWhitespace(definition) {
			pending[name] = definition
		}
	}
	return pending, nil
}

// constraintName returns the name of a `CONSTRAINT name ...` table item.
func constraintName(item string) (string, bool) {
	fields := strings.Fields(item)
	if len(fields) < 2 || !strings.EqualFold(fields[0], "CONSTRAINT") {
		return "", false
	}
	return strings.Trim(fields[1], "\"`[]"), true
}

// columnName returns the name of a column definition.
func columnName(item string) (string, bool) {
	if tableConstraintRE.MatchString(item) {
		return "", false
	}
	return columnDefinitionName(item), true
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// rewriteTableItems applies r to the column definitions and table constraints
// of a CREATE TABLE body.
func rewriteTableItems(r tableRebuild, items []string) ([]string, error) {
	pendingNullable := make(map[string]bool, len(r.nullable))
	for _, column := range r.nullable {
		pendingNullable[column] = true
	}
	pendingDatetime := make(map[string]bool, len(r.datetime))
	for _, column := range r.datetime {
		pendingDatetime[column] = true
	}
	pendingConstraints := make(map[string]bool, len(r.constraints))
	for name := range r.constraints {
		pendingConstraints[name] = true
	}
	droppedColumn := false

	kept := make([]string, 0, len(items))
	for _, item := range items {
		if tableConstraintRE.MatchString(item) {
			if name, ok := constraintName(item); ok && pendingConstraints[name] {
				kept = append(kept, r.constraints[name])
				delete(pendingConstraints, name)
				continue
			}
			if r.dropColumn == "" || !referencesIdentifier(item, r.dropColumn) {
				kept = append(kept, item)
				continue
			}
			if !droppableConstraintRE.MatchString(item) {
				return nil, fmt.Errorf("cannot rebuild %s: constraint references %s and is not a UNIQUE or FOREIGN KEY: %s",
					r.table, r.dropColumn, item)
			}
			continue
		}

		name := columnDefinitionName(item)
		if definition, ok := r.columns[name]; ok {
			kept = append(kept, definition)
			continue
		}
		if r.dropColumn != "" {
			if name == r.dropColumn {
				droppedColumn = true
				continue
			}
			if referencesIdentifier(item, r.dropColumn) {
				return nil, fmt.Errorf("cannot rebuild %s: column %s references %s: %s", r.table, name, r.dropColumn, item)
			}
		}
		if pendingDatetime[name] {
			if !textTypeRE.MatchString(item) {
				return nil, fmt.Errorf("cannot rebuild %s: column %s is not declared TEXT: %s", r.table, name, item)
			}
			item = textTypeRE.ReplaceAllString(item, "${1}DATETIME")
			delete(pendingDatetime, name)
		}
		if pendingNullable[name] {
			if !notNullRE.MatchString(item) {
				return nil, fmt.Errorf("cannot rebuild %s: column %s is not NOT NULL", r.table, name)
			}
			item = notNullRE.ReplaceAllString(item, "")
			delete(pendingNullable, name)
		}
		kept = append(kept, item)
	}

	if r.dropColumn != "" && !droppedColumn {
		return nil, fmt.Errorf("cannot rebuild %s: no column definition for %s", r.table, r.dropColumn)
	}
	for column := range pendingNullable {
		return nil, fmt.Errorf("cannot rebuild %s: no column definition for %s", r.table, column)
	}
	for column := range pendingDatetime {
		return nil, fmt.Errorf("cannot rebuild %s: no column definition for %s", r.table, column)
	}
	for name := range pendingConstraints {
		return nil, fmt.Errorf("cannot rebuild %s: no constraint named %s", r.table, name)
	}
	return kept, nil
}

// splitCreateTable returns the top-level items of a CREATE TABLE column list
// (columns and table constraints, comments removed) and any table options
// after it.
func splitCreateTable(createSQL string) ([]string, string, error) {
	stripped := stripSQLComments(createSQL)
	open := strings.Index(stripped, "(")
	closing := strings.LastIndex(stripped, ")")
	if open < 0 || closing < open {
		return nil, "", fmt.Errorf("no column list in %q", createSQL)
	}

	var items []string
	depth := 0
	var quote rune
	start := open + 1
	body := stripped[:closing]
	for i, ch := range body {
		if i <= open {
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '[':
			quote = ']'
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				items = append(items, strings.TrimSpace(body[start:i]))
				start = i + 1
			}
		}
	}
	items = append(items, strings.TrimSpace(body[start:]))
	return items, stripped[closing+1:], nil
}

// stripSQLComments removes -- and /* */ comments outside quoted text.
func stripSQLComments(s string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			out.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch {
		case ch == '\'' || ch == '"' || ch == '`':
			quote = ch
			out.WriteByte(ch)
		case ch == '[':
			quote = ']'
			out.WriteByte(ch)
		case ch == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
			out.WriteByte('\n')
		case ch == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				i = len(s)
			} else {
				i += end + 3
			}
			out.WriteByte(' ')
		default:
			out.WriteByte(ch)
		}
	}
	return out.String()
}

// columnDefinitionName returns the (unquoted) column name a column definition
// starts with.
func columnDefinitionName(item string) string {
	fields := strings.Fields(item)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], "\"`[]")
}

// referencesIdentifier reports whether sql mentions ident as a whole word, so
// idx_permission_application_id does not count as a reference to
// application_id.
func referencesIdentifier(sql, ident string) bool {
	re := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(ident) + `([^A-Za-z0-9_]|$)`)
	return re.MatchString(sql)
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// tableIndexSQL returns the CREATE statements of a table's explicit indexes.
// Indexes SQLite creates for UNIQUE and PRIMARY KEY constraints have no SQL;
// the rebuilt table's own constraints recreate them.
func tableIndexSQL(tx *gorm.DB, table string) ([]string, error) {
	var statements []string
	if err := tx.Raw(
		`SELECT sql FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND sql IS NOT NULL ORDER BY name`,
		table,
	).Scan(&statements).Error; err != nil {
		return nil, err
	}
	return statements, nil
}

// columnTypes maps each column of table to its declared type.
func columnTypes(tx *gorm.DB, table string) (map[string]string, error) {
	var columns []struct {
		Name string
		Type string
	}
	if err := tx.Raw(`SELECT name, type FROM pragma_table_info(?)`, table).Scan(&columns).Error; err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("table %s does not exist", table)
	}
	types := make(map[string]string, len(columns))
	for _, column := range columns {
		types[column.Name] = column.Type
	}
	return types, nil
}

// notNullColumns returns the columns of table declared NOT NULL.
func notNullColumns(tx *gorm.DB, table string) (map[string]bool, error) {
	var columns []struct {
		Name    string
		NotNull int
	}
	if err := tx.Raw(`SELECT name, "notnull" AS not_null FROM pragma_table_info(?)`, table).Scan(&columns).Error; err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("table %s does not exist", table)
	}
	notNull := make(map[string]bool, len(columns))
	for _, column := range columns {
		notNull[column.Name] = column.NotNull == 1
	}
	return notNull, nil
}

func tableColumns(tx *gorm.DB, table string) ([]string, error) {
	rows, err := tx.Raw(fmt.Sprintf("PRAGMA table_info(%s)", quoteIdentifier(table))).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var columns []string
	for rows.Next() {
		var cid int
		var name string
		var colType string
		var notNull int
		var dfltValue any
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return nil, err
		}
		columns = append(columns, name)
	}
	return columns, rows.Err()
}

// autoincrementSequence returns the AUTOINCREMENT counter of table, if it has
// one.
func autoincrementSequence(tx *gorm.DB, table string) (int64, bool, error) {
	hasSequenceTable, err := tableExists(tx, "sqlite_sequence")
	if err != nil {
		return 0, false, err
	}
	if !hasSequenceTable {
		return 0, false, nil
	}
	var sequences []int64
	if err := tx.Raw(`SELECT seq FROM sqlite_sequence WHERE name = ?`, table).Scan(&sequences).Error; err != nil {
		return 0, false, err
	}
	if len(sequences) == 0 {
		return 0, false, nil
	}
	return sequences[0], true, nil
}
