package dbcli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// columnPlan maps one migrated column from its SQLite declaration to the
// PostgreSQL type the target schema created for it.
type columnPlan struct {
	name       string
	sqliteType string
	pgType     string
}

// timestampLayouts covers the three text shapes TokenHub writes into SQLite,
// the date-only shape emitted by fixed-width fields, and the shape PostgreSQL
// returns for timestamptz (offset written as `+00`, no colon).
var timestampLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999-07",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05-07",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// copyTable streams one table through the PostgreSQL COPY protocol. Reading and
// writing overlap, so a table never has to fit in memory.
func copyTable(ctx context.Context, sourceDB, targetDB *sql.DB, table string, stdout io.Writer) (int64, error) {
	plans, err := columnPlans(ctx, sourceDB, targetDB, table)
	if err != nil {
		return 0, err
	}
	query := sourceSelect(table, plans)
	rows, err := sourceDB.QueryContext(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("read source rows: %w", err)
	}
	copySQL := fmt.Sprintf("COPY %s (%s) FROM STDIN", quoteIdent(table), quoteColumns(plans))
	conn, err := targetDB.Conn(ctx)
	if err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("acquire target connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	reader, writer := io.Pipe()
	streamed := make(chan int64, 1)
	streamErr := make(chan error, 1)
	go func() {
		moved, err := streamCopyRows(rows, plans, writer)
		if err != nil {
			_ = writer.CloseWithError(err)
		} else {
			_ = writer.Close()
		}
		streamed <- moved
		streamErr <- err
	}()
	var copyErr error
	err = conn.Raw(func(driverConn any) error {
		pgConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("target connection is %T, want *stdlib.Conn", driverConn)
		}
		_, err := pgConn.Conn().PgConn().CopyFrom(ctx, reader, copySQL)
		return err
	})
	if err != nil {
		// Unblock the producer so it can report its own write error instead of
		// leaking on a pipe nobody reads.
		_ = reader.CloseWithError(err)
		copyErr = err
	}
	moved := <-streamed
	streamErrValue := <-streamErr
	if copyErr != nil {
		return 0, fmt.Errorf("copy: %w", copyErr)
	}
	if streamErrValue != nil {
		return 0, fmt.Errorf("stream: %w", streamErrValue)
	}
	_, _ = fmt.Fprintf(stdout, "%-40s %8d\n", table, moved)
	return moved, nil
}

// columnPlans intersects the source columns with the target columns. Columns
// added by a newer release keep their target defaults instead of failing the
// move.
func columnPlans(ctx context.Context, sourceDB, targetDB *sql.DB, table string) ([]columnPlan, error) {
	sourceTypes, err := sqliteColumnTypes(ctx, sourceDB, table)
	if err != nil {
		return nil, err
	}
	targetTypes, err := postgresColumnTypes(ctx, targetDB, table)
	if err != nil {
		return nil, err
	}
	plans := make([]columnPlan, 0, len(targetTypes))
	for _, targetType := range targetTypes {
		sqliteType, ok := sourceTypes[targetType.name]
		if !ok {
			continue
		}
		plans = append(plans, columnPlan{name: targetType.name, sqliteType: sqliteType, pgType: targetType.pgType})
	}
	if len(plans) == 0 {
		return nil, fmt.Errorf("table %s shares no columns with the target schema", table)
	}
	return plans, nil
}

type namedType struct {
	name   string
	pgType string
}

func sqliteColumnTypes(ctx context.Context, db *sql.DB, table string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name, type FROM pragma_table_info(`+quoteLiteral(table)+`)`)
	if err != nil {
		return nil, fmt.Errorf("read source columns for %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	types := make(map[string]string)
	for rows.Next() {
		var name, declared string
		if err := rows.Scan(&name, &declared); err != nil {
			return nil, err
		}
		types[name] = declared
	}
	return types, rows.Err()
}

func postgresColumnTypes(ctx context.Context, db *sql.DB, table string) ([]namedType, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = $1
		 ORDER BY ordinal_position`, table)
	if err != nil {
		return nil, fmt.Errorf("read target columns for %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	var columns []namedType
	for rows.Next() {
		var column namedType
		if err := rows.Scan(&column.name, &column.pgType); err != nil {
			return nil, err
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

// sourceSelect casts time columns to text. The SQLite driver silently turns an
// unparseable timestamp into a zero time, which would corrupt the move, so the
// tool always sees the stored text and parses it itself.
func sourceSelect(table string, plans []columnPlan) string {
	selected := make([]string, len(plans))
	for i, plan := range plans {
		column := quoteIdent(plan.name)
		if isTimestampType(plan.sqliteType) {
			selected[i] = "CAST(" + column + " AS TEXT) AS " + column
		} else {
			selected[i] = column
		}
	}
	return "SELECT " + strings.Join(selected, ", ") + " FROM " + quoteIdent(table)
}

func streamCopyRows(rows *sql.Rows, plans []columnPlan, writer io.Writer) (int64, error) {
	defer func() { _ = rows.Close() }()
	buffer := bufio.NewWriterSize(writer, 1<<20)
	values := make([]any, len(plans))
	pointers := make([]any, len(plans))
	for i := range values {
		pointers[i] = &values[i]
	}
	line := make([]byte, 0, 4096)
	var moved int64
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return moved, err
		}
		line = line[:0]
		for i, plan := range plans {
			if i > 0 {
				line = append(line, '\t')
			}
			text, err := copyField(values[i], plan)
			if err != nil {
				return moved, fmt.Errorf("column %s: %w", plan.name, err)
			}
			if text == nil {
				line = append(line, '\\', 'N')
				continue
			}
			line = appendCopyText(line, *text)
		}
		line = append(line, '\n')
		if _, err := buffer.Write(line); err != nil {
			return moved, err
		}
		moved++
	}
	if err := rows.Err(); err != nil {
		return moved, err
	}
	return moved, buffer.Flush()
}

// copyField renders one value in PostgreSQL COPY text format.
func copyField(value any, plan columnPlan) (*string, error) {
	if value == nil {
		return nil, nil
	}
	switch {
	case isTimestampType(plan.pgType):
		raw, err := asString(value)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(raw) == "" {
			return nil, nil
		}
		parsed, err := parseTimestamp(raw)
		if err != nil {
			return nil, err
		}
		// PostgreSQL keeps microsecond resolution and rounds the seventh digit
		// up, while verification compares with UnixMicro (which truncates). Trim
		// to microseconds here so the written value is exactly what PostgreSQL
		// stores, and both sides fingerprint the same instant.
		text := parsed.UTC().Format("2006-01-02 15:04:05.999999+00")
		return &text, nil
	case isIntegerType(plan.pgType):
		number, err := asFloat(value)
		if err != nil {
			return nil, err
		}
		text := strconv.FormatInt(int64(number), 10)
		return &text, nil
	case isNumericType(plan.pgType):
		number, err := asFloat(value)
		if err != nil {
			return nil, err
		}
		text := strconv.FormatFloat(number, 'g', -1, 64)
		return &text, nil
	case isBooleanType(plan.pgType):
		flag, err := asBool(value)
		if err != nil {
			return nil, err
		}
		text := strconv.FormatBool(flag)
		return &text, nil
	default:
		raw, err := asString(value)
		if err != nil {
			return nil, err
		}
		return &raw, nil
	}
}

func appendCopyText(dst []byte, text string) []byte {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\t':
			dst = append(dst, '\\', 't')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		default:
			dst = append(dst, text[i])
		}
	}
	return dst
}

// verifyTables compares per-table row counts and an order-independent content
// fingerprint. Summation rather than XOR keeps duplicate rows significant.
func verifyTables(ctx context.Context, sourceDB, targetDB *sql.DB, tables []string, stdout io.Writer) error {
	failures := 0
	started := time.Now()
	var total int64
	for _, table := range tables {
		sourceCount, sourceDigest, err := fingerprintTable(ctx, sourceDB, targetDB, table, false)
		if err != nil {
			return fmt.Errorf("fingerprint source %s: %w", table, err)
		}
		targetCount, targetDigest, err := fingerprintTable(ctx, sourceDB, targetDB, table, true)
		if err != nil {
			return fmt.Errorf("fingerprint target %s: %w", table, err)
		}
		total += sourceCount
		if sourceCount != targetCount || sourceDigest != targetDigest {
			failures++
			_, _ = fmt.Fprintf(stdout, "MISMATCH %-32s source=%d/%016x target=%d/%016x\n",
				table, sourceCount, sourceDigest, targetCount, targetDigest)
		}
	}
	_, _ = fmt.Fprintf(stdout, "verified:            %d rows in %.1fs\n", total, time.Since(started).Seconds())
	if failures > 0 {
		return fmt.Errorf("%d table(s) did not match", failures)
	}
	return nil
}

// fingerprintTable returns the row count and fingerprint for one side of the
// move. Both sides use the same canonical form, so type differences such as
// numeric text formatting never cause a false mismatch.
func fingerprintTable(ctx context.Context, sourceDB, targetDB *sql.DB, table string, target bool) (int64, uint64, error) {
	plans, err := columnPlans(ctx, sourceDB, targetDB, table)
	if err != nil {
		return 0, 0, err
	}
	db := sourceDB
	query := sourceSelect(table, plans)
	if target {
		db = targetDB
		query = "SELECT " + quoteColumns(plans) + " FROM " + quoteIdent(table)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	values := make([]any, len(plans))
	pointers := make([]any, len(plans))
	for i := range values {
		pointers[i] = &values[i]
	}
	var count int64
	var low, high uint64
	parts := make([]string, len(plans))
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return 0, 0, err
		}
		for i, plan := range plans {
			canonical, err := canonicalField(values[i], plan)
			if err != nil {
				return 0, 0, fmt.Errorf("column %s: %w", plan.name, err)
			}
			parts[i] = canonical
		}
		sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
		rowLow := binary.BigEndian.Uint64(sum[:8])
		rowHigh := binary.BigEndian.Uint64(sum[8:16])
		var carry uint64
		low, carry = bits.Add64(low, rowLow, 0)
		high, _ = bits.Add64(high, rowHigh, carry)
		count++
	}
	return count, low ^ high, rows.Err()
}

func canonicalField(value any, plan columnPlan) (string, error) {
	if value == nil {
		return "\x00", nil
	}
	switch {
	case isTimestampType(plan.pgType):
		raw, err := asString(value)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(raw) == "" {
			return "\x00", nil
		}
		parsed, err := parseTimestamp(raw)
		if err != nil {
			return "", err
		}
		return "t" + strconv.FormatInt(parsed.UTC().UnixMicro(), 10), nil
	case isIntegerType(plan.pgType):
		number, err := asFloat(value)
		if err != nil {
			return "", err
		}
		return "i" + strconv.FormatInt(int64(number), 10), nil
	case isNumericType(plan.pgType):
		number, err := asFloat(value)
		if err != nil {
			return "", err
		}
		return "f" + strconv.FormatFloat(number, 'g', -1, 64), nil
	case isBooleanType(plan.pgType):
		flag, err := asBool(value)
		if err != nil {
			return "", err
		}
		return "b" + strconv.FormatBool(flag), nil
	default:
		raw, err := asString(value)
		if err != nil {
			return "", err
		}
		return "s" + raw, nil
	}
}

func parseTimestamp(raw string) (time.Time, error) {
	text := strings.TrimSpace(raw)
	for _, layout := range timestampLayouts {
		if parsed, err := time.ParseInLocation(layout, text, time.UTC); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", raw)
}

func asString(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case []byte:
		return string(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64), nil
	case time.Time:
		return typed.UTC().Format("2006-01-02 15:04:05.999999999+00"), nil
	case bool:
		return strconv.FormatBool(typed), nil
	default:
		return "", fmt.Errorf("unsupported value type %T", value)
	}
}

func asFloat(value any) (float64, error) {
	switch typed := value.(type) {
	case float64:
		return typed, nil
	case int64:
		return float64(typed), nil
	case string, []byte:
		raw, err := asString(value)
		if err != nil {
			return 0, err
		}
		number, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return 0, fmt.Errorf("parse number %q: %w", raw, err)
		}
		return number, nil
	default:
		return 0, fmt.Errorf("unsupported numeric type %T", value)
	}
}

func isTimestampType(declared string) bool {
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "timestamp", "datetime", "date", "timestamp with time zone", "timestamp without time zone":
		return true
	}
	return false
}

func isIntegerType(declared string) bool {
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "integer", "bigint", "smallint", "int", "int2", "int4", "int8":
		return true
	}
	return false
}

func isNumericType(declared string) bool {
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "numeric", "real", "double precision", "float", "float4", "float8", "decimal":
		return true
	}
	return false
}

func isBooleanType(declared string) bool {
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "boolean", "bool":
		return true
	}
	return false
}

// asBool normalizes the three boolean spellings SQLite allows (0/1 integers and
// the text forms the driver can return for a declared boolean column).
func asBool(value any) (bool, error) {
	switch typed := value.(type) {
	case bool:
		return typed, nil
	case int64:
		return typed != 0, nil
	case float64:
		return typed != 0, nil
	case []byte:
		return parseBoolText(string(typed))
	case string:
		return parseBoolText(typed)
	default:
		return false, fmt.Errorf("unsupported boolean value type %T", value)
	}
}

func parseBoolText(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "t", "true", "y", "yes":
		return true, nil
	case "0", "f", "false", "n", "no":
		return false, nil
	}
	return false, fmt.Errorf("unrecognized boolean %q", raw)
}

func quoteColumns(plans []columnPlan) string {
	names := make([]string, len(plans))
	for i, plan := range plans {
		names[i] = quoteIdent(plan.name)
	}
	return strings.Join(names, ", ")
}

func quoteLiteral(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}
