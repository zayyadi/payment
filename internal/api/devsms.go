package api

import (
	"html/template"
	"net/http"
	"time"

	"payments/internal/identity"
	"payments/internal/simsms"
)

// SMSInbox is the simulated SMS provider's read side (simsms.Inbox).
type SMSInbox interface {
	Recent(phone string, limit int) []simsms.Message
}

var watLocation = func() *time.Location {
	if loc, err := time.LoadLocation("Africa/Lagos"); err == nil {
		return loc
	}
	return time.FixedZone("WAT", 60*60)
}()

var devSMSPage = template.Must(template.New("sms").Funcs(template.FuncMap{
	"wat": func(t time.Time) string { return t.In(watLocation).Format("15:04:05 WAT") },
}).Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Phone}}<meta http-equiv="refresh" content="5">{{end}}
<title>Simulated SMS</title>
<style>
body{font-family:system-ui,sans-serif;max-width:560px;margin:24px auto;padding:0 16px;color:#111}
.warn{background:#fff4e5;border:1px solid #f5a623;padding:8px 12px;border-radius:6px}
input{padding:6px 8px;font-size:16px}button{padding:6px 12px;font-size:16px}
.msg{border:1px solid #ddd;border-radius:10px;padding:10px 12px;margin:10px 0}
.at{color:#666;font-size:13px}
</style></head><body>
<h1>Simulated SMS</h1>
<p class="warn">Prototype only. No SMS is sent: messages to a number appear here.
Anyone who can open this page can read the codes.</p>
<form method="get"><input name="phone" placeholder="0801 234 5678" value="{{.Raw}}" inputmode="tel">
<button>Show messages</button></form>
{{if .Error}}<p>{{.Error}}</p>{{end}}
{{if .Phone}}<p>Messages to {{.Phone}} (newest first, refreshes every 5 s):</p>
{{range .Messages}}<div class="msg"><div class="at">{{wat .At}}</div>{{.Body}}</div>
{{else}}<p>No messages yet.</p>{{end}}{{end}}
</body></html>`))

// handleDevSMS serves GET /dev/sms: the simulated SMS inbox for one number.
// The route exists only when the simulated provider is configured.
func (d Deps) handleDevSMS(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("phone")
	data := struct {
		Raw, Phone, Error string
		Messages          []simsms.Message
	}{Raw: raw}
	if raw != "" {
		if phone, err := identity.NormalizeNigerianPhone(raw); err != nil {
			data.Error = "Enter a Nigerian mobile number."
		} else {
			data.Phone = phone
			data.Messages = d.SMSInbox.Recent(phone, 20)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := devSMSPage.Execute(w, data); err != nil {
		d.Log.Error("render dev sms page", "error", err)
	}
}
