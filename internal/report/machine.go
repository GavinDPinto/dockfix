package report

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/rules"
)

// RulesDocURL is where rule documentation lives; anchors are rule IDs.
const RulesDocURL = "https://github.com/GavinDPinto/dockfix/blob/main/docs/rules.md"

// RuleAnchor returns the docs/rules.md anchor for a rule.
func RuleAnchor(r *rules.Rule) string {
	return strings.ToLower(r.ID) + "-" + r.Name
}

type jsonFinding struct {
	Rule        string          `json:"rule"`
	Name        string          `json:"name"`
	Category    rules.Category  `json:"category"`
	Severity    rules.Severity  `json:"severity"`
	Line        int             `json:"line"`
	EndLine     int             `json:"endLine"`
	Message     string          `json:"message"`
	Explanation string          `json:"explanation"`
	Fix         string          `json:"fix"`
	Fixable     rules.FixSafety `json:"fixable"`
	Suggestion  string          `json:"suggestion,omitempty"`
}

type jsonFile struct {
	Path     string        `json:"path"`
	Findings []jsonFinding `json:"findings"`
}

type jsonReport struct {
	Tool    string     `json:"tool"`
	Version string     `json:"version"`
	Files   []jsonFile `json:"files"`
	Summary Summary    `json:"summary"`
}

// JSON writes findings as a JSON document.
func JSON(w io.Writer, results []FileResult, version string) error {
	rep := jsonReport{Tool: "dockfix", Version: version, Files: []jsonFile{}, Summary: Summarize(results)}
	for _, r := range results {
		jf := jsonFile{Path: filepath.ToSlash(r.Path), Findings: []jsonFinding{}}
		for _, f := range r.Findings {
			jf.Findings = append(jf.Findings, jsonFinding{
				Rule: f.Rule.ID, Name: f.Rule.Name, Category: f.Rule.Category, Severity: f.Severity,
				Line: f.Line, EndLine: f.EndLine, Message: f.Message, Explanation: f.Rule.Explanation,
				Fix: f.FixText(), Fixable: f.Fixable(), Suggestion: f.Suggestion,
			})
		}
		rep.Files = append(rep.Files, jf)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(rep)
}

// --- SARIF 2.1.0 (https://docs.oasis-open.org/sarif/sarif/v2.1.0/)

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifText struct {
	Text     string `json:"text"`
	Markdown string `json:"markdown,omitempty"`
}

type sarifRule struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	ShortDescription     sarifText      `json:"shortDescription"`
	FullDescription      sarifText      `json:"fullDescription"`
	Help                 sarifText      `json:"help"`
	HelpURI              string         `json:"helpUri"`
	DefaultConfiguration map[string]any `json:"defaultConfiguration"`
	Properties           map[string]any `json:"properties"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	RuleIndex int             `json:"ruleIndex"`
	Level     string          `json:"level"`
	Message   sarifText       `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysical `json:"physicalLocation"`
}

type sarifPhysical struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifArtifact struct {
	URI       string `json:"uri"`
	URIBaseID string `json:"uriBaseId,omitempty"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
	EndLine   int `json:"endLine"`
}

func sarifLevel(s rules.Severity) string {
	switch s {
	case rules.Error:
		return "error"
	case rules.Warning:
		return "warning"
	default:
		return "note"
	}
}

// securitySeverity feeds GitHub code scanning's severity ranking for
// security rules (critical >= 9, high >= 7, medium >= 4, low > 0).
func securitySeverity(s rules.Severity) string {
	switch s {
	case rules.Error:
		return "8.0"
	case rules.Warning:
		return "5.0"
	default:
		return "2.0"
	}
}

// SARIF writes findings as a SARIF 2.1.0 log for GitHub code scanning.
func SARIF(w io.Writer, results []FileResult, version string) error {
	all := rules.All()
	index := map[string]int{}
	driver := sarifDriver{
		Name: "dockfix", Version: version,
		InformationURI: "https://github.com/GavinDPinto/dockfix",
	}
	for i, r := range all {
		index[r.ID] = i
		props := map[string]any{
			"tags":      []string{"dockerfile", string(r.Category)},
			"precision": "high",
		}
		if r.Category == rules.Security {
			props["tags"] = []string{"dockerfile", "security"}
			props["security-severity"] = securitySeverity(r.Severity)
		}
		driver.Rules = append(driver.Rules, sarifRule{
			ID:               r.ID,
			Name:             r.Name,
			ShortDescription: sarifText{Text: r.Title},
			FullDescription:  sarifText{Text: r.Explanation},
			Help: sarifText{
				Text:     r.Explanation + "\n\nFix: " + r.Fix,
				Markdown: r.Explanation + "\n\n**Fix:** " + r.Fix,
			},
			HelpURI:              RulesDocURL + "#" + RuleAnchor(r),
			DefaultConfiguration: map[string]any{"level": sarifLevel(r.Severity)},
			Properties:           props,
		})
	}
	run := sarifRun{Tool: sarifTool{Driver: driver}, Results: []sarifResult{}}
	for _, r := range results {
		uri := filepath.ToSlash(filepath.Clean(r.Path))
		for _, f := range r.Findings {
			start, end := f.Line, f.EndLine
			if start < 1 {
				start, end = 1, 1
			}
			run.Results = append(run.Results, sarifResult{
				RuleID:    f.Rule.ID,
				RuleIndex: index[f.Rule.ID],
				Level:     sarifLevel(f.Severity),
				Message:   sarifText{Text: f.Message + ". Fix: " + f.FixText()},
				Locations: []sarifLocation{{PhysicalLocation: sarifPhysical{
					ArtifactLocation: sarifArtifact{URI: uri, URIBaseID: "%SRCROOT%"},
					Region:           sarifRegion{StartLine: start, EndLine: end},
				}}},
			})
		}
	}
	log := sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs:    []sarifRun{run},
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(log)
}
