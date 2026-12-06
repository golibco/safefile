package csv_test

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/golibco/safefile/csv"
)

func ExampleReader() {
	in := "name,email\nAlice,alice@example.com\n"
	r := csv.NewReader(strings.NewReader(in))
	r.MaxBytes = 10 << 20 // optional: tighten the 50 MiB default

	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			fmt.Println(err)
			return
		}
		// Send values to SQL only as parameters, never with fmt.Sprintf:
		//   db.ExecContext(ctx, "INSERT INTO contacts (name, email) VALUES ($1, $2)", rec[0], rec[1])
		fmt.Println(rec)
	}
	// Output:
	// [name email]
	// [Alice alice@example.com]
}

func ExampleWriter() {
	w := csv.NewWriter(os.Stdout)
	w.Write([]string{"name", "note"})
	w.Write([]string{"Mallory", "=HYPERLINK(\"http://evil\")"})
	w.Write([]string{"Bob", "-42"})
	w.Flush()
	if err := w.Error(); err != nil {
		fmt.Println(err)
	}
	// Output:
	// name,note
	// Mallory,"'=HYPERLINK(""http://evil"")"
	// Bob,-42
}

func ExampleSchema() {
	in := "email,name,plan\nalice@example.com,Alice,pro\nbob@example.com,Bob,gold\n"
	r := csv.NewReader(strings.NewReader(in))
	r.Schema = &csv.Schema{
		Header: true, // match by name, any order
		Columns: []csv.Column{
			{Name: "name", Required: true, MaxLen: 100},
			{Name: "email", Required: true, Pattern: regexp.MustCompile(`^[^@\s]+@[^@\s]+$`)},
			{Name: "plan", Allowed: []string{"free", "pro"}},
		},
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			fmt.Println(err) // per-record: report and keep going
			continue
		}
		fmt.Println(rec) // always [name email plan]
	}
	// Output:
	// [Alice alice@example.com pro]
	// parse error on line 3, column 21: csv: column plan: field is not an allowed value
}
