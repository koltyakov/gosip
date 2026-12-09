package templates

// FbaWsTemplate : FbaWsTemplate
func FbaWsTemplate(username, password string) (string, error) {
	type fbaWsTemplate struct {
		Username string
		Password string
	}

	const src = `
		<?xml version="1.0" encoding="utf-8"?>
		<soap:Envelope xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/">
			<soap:Body>
				<Login xmlns="http://schemas.microsoft.com/sharepoint/soap/">
					<username>{{.Username}}</username>
					<password>{{.Password}}</password>
				</Login>
			</soap:Body>
		</soap:Envelope>
	`

	data := fbaWsTemplate{
		Username: escapeParamString(username),
		Password: escapeParamString(password),
	}

	return render("fbaWsTemplate", src, data)
}
