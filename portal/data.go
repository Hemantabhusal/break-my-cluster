package main

import (
	"fmt"
	"math"
	"math/rand/v2"
)

// SubjectScore represents one subject on a student's marksheet.
type SubjectScore struct {
	Code  string
	Name  string
	Marks int
	Grade string
}

// Result represents one generated exam record.
type Result struct {
	Symbol      string
	StudentName string
	Program     string
	Semester    string
	Subjects    []SubjectScore
	TotalMarks  int
	MaxMarks    int
	Percentage  float64
	GPA         float64
	Passed      bool
}

// Store holds an in-memory map of generated exam results keyed by symbol number.
type Store struct {
	records map[string]Result
	samples []string
}

type subjectDef struct {
	code string
	name string
}

var defaultSubjects = []subjectDef{
	{code: "CT701", name: "Distributed Systems"},
	{code: "CT702", name: "Cloud & DevOps Engineering"},
	{code: "CT703", name: "Computer Networks"},
	{code: "CT704", name: "Operating Systems"},
	{code: "CT705", name: "Software Reliability"},
}

// NewGeneratedStore deterministically creates synthetic student records so the portal
// needs no external database and contains no real student data.
func NewGeneratedStore(count int) *Store {
	if count <= 0 {
		count = 100
	}

	rng := rand.New(rand.NewPCG(20260401, 790001))
	records := make(map[string]Result, count)
	var samples []string

	for i := 1; i <= count; i++ {
		symbol := fmt.Sprintf("%d", 790000+i)
		subjects := make([]SubjectScore, len(defaultSubjects))
		total := 0
		passed := true

		for j, sub := range defaultSubjects {
			// Bias scores toward passing while keeping realistic variation.
			marks := 36 + rng.IntN(63)
			if i <= 3 && marks < 55 {
				marks = 68 + rng.IntN(25)
			}
			if marks < 40 {
				passed = false
			}
			total += marks
			subjects[j] = SubjectScore{
				Code:  sub.code,
				Name:  sub.name,
				Marks: marks,
				Grade: gradeForMarks(marks),
			}
		}

		maxMarks := len(defaultSubjects) * 100
		pct := math.Round(float64(total)/float64(maxMarks)*10000) / 100
		gpa := math.Round((pct/25.0)*100) / 100
		if !passed && gpa > 1.99 {
			gpa = 1.80
		}

		records[symbol] = Result{
			Symbol:      symbol,
			StudentName: fmt.Sprintf("Candidate %04d", i),
			Program:     "B.E. Computer Engineering",
			Semester:    "IV / II",
			Subjects:    subjects,
			TotalMarks:  total,
			MaxMarks:    maxMarks,
			Percentage:  pct,
			GPA:         gpa,
			Passed:      passed,
		}

		if i == 1 || i == 42 || i == 128 || (len(samples) < 3 && i == count) {
			samples = append(samples, symbol)
		}
	}

	return &Store{
		records: records,
		samples: samples,
	}
}

// Lookup returns the result for a symbol number if present.
func (s *Store) Lookup(symbol string) (Result, bool) {
	r, ok := s.records[symbol]
	return r, ok
}

// Samples returns a short list of valid symbol numbers for quick lookup links.
func (s *Store) Samples() []string {
	out := make([]string, len(s.samples))
	copy(out, s.samples)
	return out
}

func gradeForMarks(m int) string {
	switch {
	case m >= 90:
		return "A"
	case m >= 80:
		return "A-"
	case m >= 70:
		return "B+"
	case m >= 60:
		return "B"
	case m >= 50:
		return "C+"
	case m >= 40:
		return "C"
	default:
		return "F"
	}
}
