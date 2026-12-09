package ondemand

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/koltyakov/lorca"
)

// dimension struct for defining height and width
type dimension struct {
	Width  int
	Height int
}

// Settings dialog window size
var dlg = &dimension{
	Width:  580,
	Height: 530,
}

// onDemandAuthFlow authenticates using On-Demand flow
func (c *AuthCnfg) onDemandAuthFlow(ctx context.Context, initialCookies *Cookies) (*Cookies, error) {
	// DevTools websocket origin is allowed by lorca (Chrome 111+ requirement, #6)
	var args []string
	if c.ChromeArgs != nil {
		args = chromeArgs(*c.ChromeArgs)
	}

	startURL := fmt.Sprintf("data:text/html;base64,%s", base64.StdEncoding.EncodeToString([]byte(getStartHTML(c.SiteURL))))
	ui, err := lorca.New(startURL, "", dlg.Width, dlg.Height, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ui.Close() }()

	centerWindow(ui)

	if initialCookies != nil {
		for _, cookie := range *initialCookies {
			ui.Send("Network.setCookie", cookie.toMap())
		}
	}

	_ = ui.Load(c.SiteURL)

	// Wait for the sign in to land on the site, then read its cookies.
	// The result is passed over a channel: the browser exit (ui.Done) gives no
	// memory ordering guarantees for values written by the polling goroutine.
	type flowResult struct {
		cookies *Cookies
		err     error
	}
	result := make(chan flowResult, 1)
	go func() {
		currentURL := ""
		for !strings.Contains(strings.ToLower(currentURL), strings.ToLower(c.SiteURL)) {
			select {
			case <-ui.Done():
				return // the window is closed by the user
			case <-time.After(100 * time.Millisecond):
			}
			currentURL = ui.Eval("window.location.href").String()
		}
		cookies := &Cookies{}
		resp := ui.Send("Network.getCookies", nil)
		if err := resp.Err(); err != nil {
			result <- flowResult{err: err}
			return
		}
		if err := resp.Object()["cookies"].To(&cookies); err != nil {
			result <- flowResult{err: err}
			return
		}
		result <- flowResult{cookies: cookies}
	}()

	var res flowResult
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res = <-result:
	case <-ui.Done():
		res.err = fmt.Errorf("the sign in window is closed")
	}
	if res.err != nil {
		return nil, res.err
	}
	if res.cookies == nil || len(*res.cookies) == 0 {
		return nil, fmt.Errorf("can't get authentication cookies")
	}
	return res.cookies, nil // the browser is closed with the deferred ui.Close
}

// chromeArgs builds Chrome command line switches, names are accepted with or without "--" prefix
func chromeArgs(params map[string]string) []string {
	args := make([]string, 0, len(params))
	for name, val := range params {
		arg := "--" + strings.TrimLeft(name, "-")
		if arg == "--" {
			continue
		}
		if val != "" {
			arg += "=" + val
		}
		args = append(args, arg)
	}
	sort.Strings(args) // stable order
	return args
}

func getStartHTML(siteURL string) string {
	return `
		<html>
			<head lang="en">
				<title>Connecting to site: ` + siteURL + `</title>
				<style>
					body {
						background-color: #4b4242;
						font-family: "Segoe UI", "Segoe UI Web (West European)", "Segoe UI", -apple-system, BlinkMacSystemFont, Roboto, "Helvetica Neue", sans-serif;
						text-align: center;
					}
					.header {
						color: #fff;
						margin-top: 160px;
					}
					svg {
						height: 90px;
					}
				</style>
			</head>
			<body>
				<h1 class="header">Connecting to site</h1>
				<svg version="1.1" id="L7" xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" x="0px" y="0px" viewBox="0 0 100 100" enable-background="new 0 0 100 100" xml:space="preserve">
					<path fill="#fff" d="M31.6,3.5C5.9,13.6-6.6,42.7,3.5,68.4c10.1,25.7,39.2,38.3,64.9,28.1l-3.1-7.9c-21.3,8.4-45.4-2-53.8-23.3c-8.4-21.3,2-45.4,23.3-53.8L31.6,3.5z">
						<animateTransform attributeName="transform" attributeType="XML" type="rotate"dur="2s" from="0 50 50"to="360 50 50" repeatCount="indefinite" />
					</path>
					<path fill="#fff" d="M42.3,39.6c5.7-4.3,13.9-3.1,18.1,2.7c4.3,5.7,3.1,13.9-2.7,18.1l4.1,5.5c8.8-6.5,10.6-19,4.1-27.7c-6.5-8.8-19-10.6-27.7-4.1L42.3,39.6z">
						<animateTransform attributeName="transform" attributeType="XML" type="rotate"dur="1s" from="0 50 50"to="-360 50 50" repeatCount="indefinite" />
					</path>
					<path fill="#fff" d="M82,35.7C74.1,18,53.4,10.1,35.7,18S10.1,46.6,18,64.3l7.6-3.4c-6-13.5,0-29.3,13.5-35.3s29.3,0,35.3,13.5L82,35.7z">
						<animateTransform attributeName="transform" attributeType="XML" type="rotate"dur="2s" from="0 50 50"to="360 50 50" repeatCount="indefinite" />
					</path>
				</svg>
			</body>
		</html>
	`
}

// centerWindow places the sign in window in the middle of the screen it's opened on.
// Screen dimensions are read from the window's own page, so no extra browser is started.
func centerWindow(ui lorca.UI) {
	screen := struct {
		Width  int `json:"w"`
		Height int `json:"h"`
		Left   int `json:"l"`
		Top    int `json:"t"`
	}{}
	if err := ui.Eval(`({w: screen.availWidth, h: screen.availHeight, l: screen.availLeft || 0, t: screen.availTop || 0})`).To(&screen); err != nil {
		return
	}
	if screen.Width < dlg.Width || screen.Height < dlg.Height {
		return
	}
	_ = ui.SetBounds(lorca.Bounds{
		Left:   screen.Left + (screen.Width-dlg.Width)/2,
		Top:    screen.Top + (screen.Height-dlg.Height)/2,
		Width:  dlg.Width,
		Height: dlg.Height,
	})
}
