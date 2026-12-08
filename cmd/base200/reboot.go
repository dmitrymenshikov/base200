package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// rebootCmd is a CLI counterpart of the dashboard button. It uses the same
// API and therefore the same safe reboot path as the web panel.
func rebootCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "reboot",
		Short: "Gracefully reboot the server (all Base200 modules come back automatically)",
		RunE: func(_ *cobra.Command, _ []string) error {
			if !yes {
				info, err := os.Stdin.Stat()
				if err != nil || info.Mode()&os.ModeCharDevice == 0 {
					return fmt.Errorf("pass --yes to confirm reboot")
				}
				fmt.Println("Сервер будет перезагружен. Сайты и панель станут недоступны на время загрузки.")
				fmt.Print("Перезагрузить сервер? [y/N]: ")
				answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
				if err != nil && answer == "" {
					return fmt.Errorf("read confirmation: %w", err)
				}
				switch strings.ToLower(strings.TrimSpace(answer)) {
				case "y", "yes", "да":
				default:
					return nil
				}
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			result, err := c.Reboot()
			if err != nil {
				return err
			}
			return emit(result, func() {
				fmt.Println("Сервер перезагружается. Проверьте состояние через минуту: base200 status")
				if enabled, ok := result["enabled"].([]any); ok && len(enabled) > 0 {
					fmt.Printf("Включено в автозапуск: %v\n", enabled)
				}
				if warnings, ok := result["warnings"].([]any); ok && len(warnings) > 0 {
					fmt.Printf("Предупреждения: %v\n", warnings)
				}
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the interactive confirmation")
	return cmd
}
