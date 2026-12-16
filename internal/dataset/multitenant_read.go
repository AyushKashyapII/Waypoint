package dataset

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
)

// ReadAttributesFile reads an attributes.csv written by WriteDir.
// Entry i of the result describes base vector i.
func ReadAttributesFile(path string) ([]Attributes, error) {
	var attrs []Attributes
	err := readCSV(path, []string{"row_id", "tenant_id", "category", "price"}, func(line int, rec []string) error {
		rowID, err := strconv.Atoi(rec[0])
		if err != nil || rowID != len(attrs) {
			return fmt.Errorf("row_id %q: expected %d", rec[0], len(attrs))
		}
		tenant, err := strconv.Atoi(rec[1])
		if err != nil {
			return fmt.Errorf("tenant_id: %w", err)
		}
		price, err := strconv.ParseFloat(rec[3], 64)
		if err != nil {
			return fmt.Errorf("price: %w", err)
		}
		attrs = append(attrs, Attributes{TenantID: tenant, Category: rec[2], Price: price})
		return nil
	})
	return attrs, err
}

// ReadQueriesFile reads a queries.csv written by WriteDir.
// Entry i of the result describes query vector i.
func ReadQueriesFile(path string) ([]QueryTenant, error) {
	var queries []QueryTenant
	err := readCSV(path, []string{"query_id", "tenant_id", "bucket"}, func(line int, rec []string) error {
		queryID, err := strconv.Atoi(rec[0])
		if err != nil || queryID != len(queries) {
			return fmt.Errorf("query_id %q: expected %d", rec[0], len(queries))
		}
		tenant, err := strconv.Atoi(rec[1])
		if err != nil {
			return fmt.Errorf("tenant_id: %w", err)
		}
		queries = append(queries, QueryTenant{TenantID: tenant, Bucket: Bucket(rec[2])})
		return nil
	})
	return queries, err
}

// readCSV checks the header, then calls fn for every record.
func readCSV(path string, header []string, fn func(line int, rec []string) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	r := csv.NewReader(bufio.NewReader(f))
	r.FieldsPerRecord = len(header)
	r.ReuseRecord = true

	got, err := r.Read()
	if err != nil {
		return fmt.Errorf("%s: reading header: %w", path, err)
	}
	if !slices.Equal(got, header) {
		return fmt.Errorf("%s: header %v, want %v", path, got, header)
	}
	for line := 2; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if err := fn(line, rec); err != nil {
			return fmt.Errorf("%s line %d: %w", path, line, err)
		}
	}
}
