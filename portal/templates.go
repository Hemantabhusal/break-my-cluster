package main

import "html/template"

type searchPageData struct {
	Samples []string
	Version string
	Error   string
}

type resultPageData struct {
	Result  Result
	Version string
}

const pageStyles = `
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  background: #f4f6f8;
  color: #16202a;
  line-height: 1.5;
}
main {
  max-width: 720px;
  margin: 2rem auto;
  padding: 0 1rem;
}
.card {
  background: #ffffff;
  border: 1px solid #d9e2ec;
  border-radius: 10px;
  padding: 1.5rem;
  box-shadow: 0 2px 8px rgba(15, 23, 42, 0.05);
}
h1 {
  margin: 0 0 0.35rem;
  font-size: 1.55rem;
}
.subtitle {
  margin: 0 0 1.25rem;
  color: #486581;
  font-size: 0.95rem;
}
form {
  display: flex;
  gap: 0.5rem;
  flex-wrap: wrap;
}
input[type="text"] {
  flex: 1 1 220px;
  padding: 0.7rem 0.85rem;
  border: 1px solid #bcccdc;
  border-radius: 6px;
  font-size: 1rem;
}
button {
  padding: 0.7rem 1.25rem;
  border: none;
  border-radius: 6px;
  background: #1d4ed8;
  color: #ffffff;
  font-size: 1rem;
  font-weight: 600;
  cursor: pointer;
}
button:hover { background: #1e40af; }
.samples {
  margin-top: 1rem;
  font-size: 0.9rem;
  color: #486581;
}
.samples a {
  display: inline-block;
  margin-right: 0.45rem;
  padding: 0.2rem 0.55rem;
  border-radius: 999px;
  background: #e0ecff;
  color: #1e3a8a;
  text-decoration: none;
  font-weight: 600;
}
.alert {
  margin-top: 1rem;
  padding: 0.75rem 1rem;
  border-radius: 6px;
  background: #fee2e2;
  color: #991b1b;
  border: 1px solid #fecaca;
}
.meta {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 0.75rem;
  margin: 1rem 0 1.25rem;
  padding: 0.9rem;
  background: #f8fafc;
  border-radius: 8px;
}
.meta dt { font-size: 0.78rem; text-transform: uppercase; color: #627d98; }
.meta dd { margin: 0.15rem 0 0; font-weight: 600; }
table {
  width: 100%;
  border-collapse: collapse;
  margin-top: 0.75rem;
}
th, td {
  padding: 0.6rem 0.5rem;
  border-bottom: 1px solid #e2e8f0;
  text-align: left;
}
th { font-size: 0.85rem; color: #486581; }
.badge {
  display: inline-block;
  padding: 0.2rem 0.65rem;
  border-radius: 999px;
  font-size: 0.85rem;
  font-weight: 700;
}
.pass { background: #dcfce7; color: #166534; }
.fail { background: #fee2e2; color: #991b1b; }
.footer {
  margin-top: 1.25rem;
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 0.85rem;
  color: #627d98;
}
.footer a { color: #1d4ed8; text-decoration: none; font-weight: 600; }
`

var searchTmpl = template.Must(template.New("search").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Exam Result Portal</title>
  <style>` + pageStyles + `</style>
</head>
<body>
  <main>
    <div class="card">
      <h1>Exam Result Portal</h1>
      <p class="subtitle">Enter a symbol number to view the semester marksheet.</p>
      <form action="/result" method="get">
        <input type="text" name="symbol" placeholder="e.g. 790001" required autocomplete="off">
        <button type="submit">Check Result</button>
      </form>
      {{if .Error}}
      <div class="alert">{{.Error}}</div>
      {{end}}
      <div class="samples">
        Sample symbol numbers:
        {{range .Samples}}<a href="/result?symbol={{.}}">{{.}}</a>{{end}}
      </div>
      <div class="footer">
        <span>Synthetic demo data</span>
        <span>Version {{.Version}}</span>
      </div>
    </div>
  </main>
</body>
</html>
`))

var resultTmpl = template.Must(template.New("result").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Result {{.Result.Symbol}} - Exam Result Portal</title>
  <style>` + pageStyles + `</style>
</head>
<body>
  <main>
    <div class="card">
      <h1>Marksheet &mdash; {{.Result.Symbol}}</h1>
      <p class="subtitle">{{.Result.Program}} &middot; Semester {{.Result.Semester}}</p>
      <dl class="meta">
        <div><dt>Candidate</dt><dd>{{.Result.StudentName}}</dd></div>
        <div><dt>Total Marks</dt><dd>{{.Result.TotalMarks}} / {{.Result.MaxMarks}}</dd></div>
        <div><dt>GPA</dt><dd>{{printf "%.2f" .Result.GPA}}</dd></div>
        <div>
          <dt>Status</dt>
          <dd>{{if .Result.Passed}}<span class="badge pass">PASS</span>{{else}}<span class="badge fail">FAIL</span>{{end}}</dd>
        </div>
      </dl>
      <table>
        <thead>
          <tr><th>Code</th><th>Subject</th><th>Marks</th><th>Grade</th></tr>
        </thead>
        <tbody>
          {{range .Result.Subjects}}
          <tr>
            <td>{{.Code}}</td>
            <td>{{.Name}}</td>
            <td>{{.Marks}}</td>
            <td>{{.Grade}}</td>
          </tr>
          {{end}}
        </tbody>
      </table>
      <div class="footer">
        <a href="/">&larr; Check another symbol</a>
        <span>Version {{.Version}}</span>
      </div>
    </div>
  </main>
</body>
</html>
`))
