package helpers

import (
	"fmt"
	"reflect"
	"time"

	"github.com/koltyakov/gosip"
	u "github.com/koltyakov/gosip/test/utils"
)

// CheckAuth : common test case
func CheckAuth(auth gosip.AuthCnfg, cnfgPath string, required []string) error {
	err := auth.ReadConfig(u.ResolveCnfgPath(cnfgPath))
	if err != nil {
		return err
	}

	if err := CheckAuthProps(auth, required); err != nil {
		return err
	}

	if auth.GetStrategy() == "ntlm" || auth.GetStrategy() == "anonymous" {
		return nil
	}

	token, _, err := auth.GetAuth()
	if err != nil {
		return err
	}
	if token == "" {
		return fmt.Errorf("accessToken is blank")
	}

	// Further auth should involve caching and be instant. The fastest of a few reads is checked:
	// a single read can be delayed by a busy machine (e.g. a CI runner with the race detector),
	// while a read which isn't cached is never instant.
	fastest := time.Duration(1<<63 - 1)
	for range 5 {
		startAt := time.Now()
		token, _, err = auth.GetAuth()
		if err != nil {
			return err
		}
		fastest = min(fastest, time.Since(startAt))
		if token == "" {
			return fmt.Errorf("accessToken is blank")
		}
	}
	if fastest > time.Millisecond {
		return fmt.Errorf("possible caching issue, too slow read: %f", fastest.Seconds())
	}

	return nil
}

// CheckAuthProps : checks if all required props are provided
func CheckAuthProps(auth gosip.AuthCnfg, required []string) error {
	var missedProps []string
	for _, prop := range required {
		v := getPropVal(auth, prop)
		if v == "" {
			// return fmt.Errorf("doesn't contain required property value: %s", prop)
			missedProps = append(missedProps, prop)
		}
	}
	if len(missedProps) == 1 {
		return fmt.Errorf("doesn't contain required property value: %s", missedProps[0])
	}
	if len(missedProps) > 1 {
		return fmt.Errorf("doesn't contain required properties: %+v", missedProps)
	}
	return nil
}

func getPropVal(v gosip.AuthCnfg, field string) string {
	r := reflect.ValueOf(v)
	f := reflect.Indirect(r).FieldByName(field)
	if !f.IsValid() {
		return ""
	}
	return f.String()
}
