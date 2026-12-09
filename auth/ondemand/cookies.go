package ondemand

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

var (
	cookiesCheck = []string{"FedAuth", "EdgeAccessCookie"}
)

// Cookies type
type Cookies []Cookie

// Cookie struct
type Cookie struct {
	Domain  string  `json:"domain"`
	Name    string  `json:"name"`
	Value   string  `json:"value"`
	Expires float64 `json:"expires"`
}

func (cookies *Cookies) toString() string {
	res := ""
	for _, cookie := range *cookies {
		if !cookie.live() {
			continue
		}
		if len(res) > 0 {
			res += "; "
		}
		res += fmt.Sprintf("%s=%s", cookie.Name, cookie.Value)
	}
	return res
}

func (cookies *Cookies) isExpired() bool {
	if !cookies.usable() {
		return true
	}
	for _, cookie := range *cookies {
		if slices.Contains(cookiesCheck, cookie.Name) && cookie.isExpired() {
			return true
		}
	}
	return false
}

// Sites can use custom authentication cookies. Keep live custom cookies,
// but never accept a sign-in that deleted one of its authentication cookies.
func (cookies *Cookies) usable() bool {
	if cookies == nil {
		return false
	}
	anyLive := false
	for _, cookie := range *cookies {
		if cookie.live() {
			anyLive = true
		} else if slices.Contains(cookiesCheck, cookie.Name) {
			return false
		}
	}
	return anyLive
}

func (cookies *Cookies) getExpire() int64 {
	var exp int64 = -1
	for _, check := range cookiesCheck {
		for _, cookie := range *cookies {
			if cookie.Name == check {
				e := cookie.getExpire()
				if e != -1 && (exp == -1 || e < exp) {
					exp = e
				}
			}
		}
	}
	return exp
}

func (cookie *Cookie) live() bool {
	return cookie.Name != "" && cookie.Value != "" && (cookie.Expires == -1 || cookie.getExpire() > time.Now().Unix())
}

func (cookie *Cookie) isExpired() bool {
	if cookie.Expires == -1 {
		return false
	}
	sec, dec := math.Modf(cookie.Expires)
	expireTime := time.Unix(int64(sec), int64(dec*(1e9)))
	return !time.Now().Add(time.Minute).Before(expireTime)
}

func (cookie *Cookie) getExpire() int64 {
	sec, dec := math.Modf(cookie.Expires)
	expireTime := time.Unix(int64(sec), int64(dec*(1e9)))
	return expireTime.Unix()
}

func (cookie *Cookie) toMap() map[string]any {
	res := map[string]any{}
	raw, _ := json.Marshal(cookie)
	_ = json.Unmarshal(raw, &res)
	return res
}
