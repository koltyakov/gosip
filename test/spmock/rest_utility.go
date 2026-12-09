package spmock

import (
	"strings"
	"time"
)

/* SP.Utilities.Utility.SendEmail */

func init() {
	onMethod("root", "sp.utilities.utility.sendemail", func(c *ctx, _ rootNode, _ segment) (any, error) {
		props, ok := bodyParam(c.jsonBody(), "properties")
		if !ok {
			return nil, errBadRequest("The parameter properties does not exist in method SendEmail.")
		}
		_, to, _ := lookupProp(props, "To")
		_, cc, _ := lookupProp(props, "CC")
		_, bcc, _ := lookupProp(props, "BCC")
		recipients := append(append(stringList(to), stringList(cc)...), stringList(bcc)...)
		if len(stringList(to)) == 0 && len(recipients) == 0 {
			return nil, errServer("A recipient must be specified.")
		}
		for _, r := range recipients {
			if !c.validRecipient(r) {
				return nil, errServer("The e-mail message cannot be sent. Make sure the e-mail has a valid recipient.")
			}
		}
		if from := strParam(props, "From"); from != "" && !strings.Contains(from, "@") {
			return nil, errServer("The e-mail message cannot be sent. Make sure the e-mail has a valid sender.")
		}
		sent, _ := c.m.ext["sentEmails"].([]map[string]any)
		c.m.ext["sentEmails"] = append(sent, map[string]any{
			"From": strParam(props, "From"), "To": stringList(to), "CC": stringList(cc), "BCC": stringList(bcc),
			"Subject": strParam(props, "Subject"), "Body": strParam(props, "Body"), "Sent": time.Now().UTC(),
		})
		return voidResult(c, "SendEmail"), nil
	})
}

// validRecipient accepts tenant users, site users and site groups
func (c *ctx) validRecipient(r string) bool {
	r = strings.TrimSpace(r)
	if r == "" {
		return false
	}
	at := strings.Index(r, "@")
	if at > 0 && at < len(r)-1 && !strings.ContainsAny(r, " ;,") {
		if isTenantEmail(r) {
			return true
		}
	}
	for _, u := range c.m.users {
		if strings.EqualFold(u.email, r) || strings.EqualFold(u.loginName, r) {
			return true
		}
	}
	for _, g := range c.m.groups {
		if strings.EqualFold(g.title, r) {
			return true
		}
	}
	return false
}
