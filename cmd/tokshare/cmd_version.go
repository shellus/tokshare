package main

import (
	"fmt"

	"tokshare/internal/ota"
)

func init() {
	register("version", "打印当前版本号", func([]string) error {
		fmt.Println(ota.Version)
		return nil
	})
}
