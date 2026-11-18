package migrate

import (
	"strconv"
	"strings"
)

// ExampleValue is one row of spec/config/migrate-example.json.
type ExampleValue struct {
	Key, Value string
	Number     bool // compared by value, else as text after trimming
}

// ExampleTable is spec/config/migrate-example.json: the [isp] values of the shipped Python
// example (config/nmb.conf.example@ad3758c:111-115, fictitious) and the key of the owner's answer.
type ExampleTable struct {
	AnswerKey string
	Values    []ExampleValue
}

// DefaultExampleTable is the table as built in; TestExampleTableMatchesSpec compares it with
// the spec file.
func DefaultExampleTable() ExampleTable {
	return ExampleTable{
		AnswerKey: "isp.example_values_confirmed",
		Values: []ExampleValue{
			{Key: "isp.name", Value: "Example Fiber Internet"},
			{Key: "isp.account_id", Value: "CUST-104928"},
			{Key: "isp.circuit_id", Value: "CKT-FIBER-01"},
			{Key: "isp.contract_down_mbps", Value: "1000", Number: true},
			{Key: "isp.contract_up_mbps", Value: "500", Number: true},
		},
	}
}

// ExampleUnconfirmed is decision Q2 (brief 3.11): true when the file holds all of the example's
// values unchanged together and the owner has not answered (answer key absent or not a true
// bool word). The store then changes nothing and gives the notice isp_example_values; the
// snapshot's ISP.ContractUnconfirmed() is this value.
func (t ExampleTable) ExampleUnconfirmed(v Values) bool {
	for _, e := range t.Values {
		got, ok := v.Get(e.Key)
		if !ok || !sameValue(e, got) {
			return false
		}
	}
	answer, _ := v.Get(t.AnswerKey)
	return !trueWord(answer)
}

// Notice is the isp_example_values notice, which names no value.
func (t ExampleTable) Notice() Notice {
	return Notice{Code: CodeISPExampleValues, Key: t.AnswerKey, Params: map[string]string{}}
}

func sameValue(e ExampleValue, got string) bool {
	got = strings.TrimSpace(got)
	if !e.Number {
		return got == e.Value
	}
	a, errA := strconv.ParseFloat(got, 64)
	b, errB := strconv.ParseFloat(e.Value, 64)
	return errA == nil && errB == nil && a == b
}

// trueWord is the bool type's true words of F-04a 3.3, any case.
func trueWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "yes", "true", "on":
		return true
	}
	return false
}
