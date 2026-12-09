package spmock

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

/*
List webhooks: List/Subscriptions (Microsoft.SharePoint.Webhooks.Subscription).

As in SharePoint Online, a subscription expires within 180 days and its
notification URL must be an https endpoint passing the validation handshake:
it is called with a `validationtoken` query parameter and must echo the token
in a plain text 200 response within 5 seconds.
*/

const maxSubscriptionLifetime = 180 * 24 * time.Hour

type subscription struct {
	id              string
	list            *list
	notificationURL string
	expiration      time.Time
	clientState     string
	resourceData    string
}

func (m *model) subscriptions() map[string]*subscription {
	res, ok := m.ext["subscriptions"].(map[string]*subscription)
	if !ok {
		res = map[string]*subscription{}
		m.ext["subscriptions"] = res
	}
	return res
}

func (s *subscription) kind() string     { return "subscription" }
func (s *subscription) typeName() string { return "Microsoft.SharePoint.Webhooks.Subscription" }
func (s *subscription) uri(c *ctx) string {
	return s.list.uri(c) + "/Subscriptions('" + s.id + "')"
}

func (s *subscription) props(_ *ctx) map[string]any {
	var clientState, resourceData any
	if s.clientState != "" {
		clientState = s.clientState
	}
	if s.resourceData != "" {
		resourceData = s.resourceData
	}
	return map[string]any{
		"clientState":        clientState,
		"expirationDateTime": s.expiration.UTC().Format("2006-01-02T15:04:05.0000000Z"),
		"id":                 s.id,
		"notificationUrl":    s.notificationURL,
		"resource":           s.list.id,
		"resourceData":       resourceData,
		"scenarios":          []string{},
	}
}

func parseExpiration(v any) (time.Time, error) {
	str, _ := v.(string)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, str); err == nil {
			return t.UTC().Truncate(time.Second), nil
		}
	}
	return time.Time{}, errBadRequest("Invalid expirationDateTime value '" + str + "'.")
}

func validateExpiration(t time.Time) error {
	now := time.Now().UTC()
	if !t.After(now) {
		return errBadRequest("The expiration date time of the subscription can not be in the past.")
	}
	if t.After(now.Add(maxSubscriptionLifetime)) {
		return errBadRequest("The expiration date time of the subscription can not be more than 6 months (180 days) from now.")
	}
	return nil
}

// validateNotificationURL performs the subscription validation handshake
func (c *ctx) validateNotificationURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return errBadRequest("Invalid notification url '" + raw + "'. Notification URL must be a valid absolute https URL.")
	}
	token := newGUID()
	q := u.Query()
	q.Set("validationtoken", token)
	u.RawQuery = q.Encode()

	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, u.String(), nil)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	failed := errBadRequest("Failed to validate the notification URL '" + raw + "'.")
	resp, err := c.site.srv.Client().Do(req)
	if err != nil {
		return failed
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != token {
		return failed
	}
	return nil
}

// applySubscription validates and applies subscription properties
func (c *ctx) applySubscription(s *subscription, body map[string]any, creating bool) error {
	if _, v, ok := lookupProp(body, "expirationDateTime"); ok {
		t, err := parseExpiration(v)
		if err != nil {
			return err
		}
		if err := validateExpiration(t); err != nil {
			return err
		}
		s.expiration = t
	} else if creating {
		return errBadRequest("The expirationDateTime property is required.")
	}
	if _, v, ok := lookupProp(body, "notificationUrl"); ok {
		raw, _ := v.(string)
		if err := c.validateNotificationURL(raw); err != nil {
			return err
		}
		s.notificationURL = raw
	} else if creating {
		return errBadRequest("The notificationUrl property is required.")
	}
	if _, v, ok := lookupProp(body, "clientState"); ok {
		s.clientState = anyToString(v)
		if len(s.clientState) > 255 {
			return errBadRequest("The clientState value can not exceed 255 characters.")
		}
	}
	if _, v, ok := lookupProp(body, "resourceData"); ok {
		s.resourceData = anyToString(v)
	}
	return nil
}

func subscriptionsColl(c *ctx, l *list) *coll {
	var items []entity
	for _, s := range c.m.subscriptions() {
		if s.list == l && s.expiration.After(time.Now().UTC()) {
			items = append(items, s)
		}
	}
	return &coll{
		k: "subscriptions", typ: "Microsoft.SharePoint.Webhooks.Subscription", curi: l.uri(c) + "/Subscriptions", items: items, owner: l,
		index: func(c *ctx, seg segment) (any, error) { return subscriptionByID(c, l, seg.str("", 0)) },
		add: func(c *ctx, body map[string]any) (any, error) {
			if res := strParam(body, "resource"); res != "" && !resourceMatchesList(c, l, res) {
				return nil, errBadRequest("The resource '" + res + "' doesn't match the list the subscription is created for.")
			}
			s := &subscription{id: newGUID(), list: l}
			if err := c.applySubscription(s, body, true); err != nil {
				return nil, err
			}
			c.m.subscriptions()[strings.ToLower(s.id)] = s
			return s, nil
		},
	}
}

// resourceMatchesList checks a subscription resource: a list ID or a list API URL
func resourceMatchesList(c *ctx, l *list, res string) bool {
	if strings.EqualFold(strings.Trim(res, "{}"), l.id) {
		return true
	}
	lower := strings.ToLower(res)
	return strings.Contains(lower, strings.ToLower(l.id)) ||
		strings.Contains(lower, "getbytitle('"+strings.ToLower(strings.ReplaceAll(l.title, "'", "''"))+"')") ||
		strings.Contains(lower, strings.ToLower(l.serverRelativeURL()))
}

func subscriptionByID(c *ctx, l *list, id string) (any, error) {
	id = strings.Trim(id, "{}")
	if !isGUID(id) {
		return nil, errBadRequest("Invalid subscription id '" + id + "'. The id must be a valid GUID.")
	}
	if s, ok := c.m.subscriptions()[strings.ToLower(id)]; ok && s.list == l && s.expiration.After(time.Now().UTC()) {
		return s, nil
	}
	return nil, errNotFound("The subscription with id '" + id + "' was not found.")
}

func init() {
	onProp("list", "subscriptions", func(c *ctx, l *list, _ segment) (any, error) { return subscriptionsColl(c, l), nil })
	onMethod("coll:subscriptions", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) {
		return subscriptionByID(c, cl.owner.(*list), s.str("", 0))
	})
	onUpdate("subscription", func(c *ctx, s *subscription, body map[string]any) (any, error) {
		upd := *s
		if err := c.applySubscription(&upd, body, false); err != nil {
			return nil, err
		}
		*s = upd
		return nil, nil
	})
	onDelete("subscription", func(c *ctx, s *subscription) error {
		delete(c.m.subscriptions(), strings.ToLower(s.id))
		return nil
	})
}
