package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// siteUpdateCmd toggles a site's nginx vhost from the CLI. The API PATCH also
// accepts other fields, but enable/disable is the one thing the CLI lacked.
func siteUpdateCmd() *cobra.Command {
	var active, inactive bool
	cmd := &cobra.Command{
		Use:   "update <name|id>",
		Short: "Enable or disable a site (--active/--inactive)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if active == inactive {
				return fmt.Errorf("specify exactly one of --active or --inactive")
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			site, err := findSite(c, args[0])
			if err != nil {
				return err
			}
			if err := c.SetSiteActive(site.ID, active); err != nil {
				return err
			}
			state := "disabled"
			if active {
				state = "enabled"
			}
			return emit(map[string]any{"site": site.Name, "id": site.ID, "active": active}, func() {
				fmt.Printf("Site %s (id %d) %s\n", site.Name, site.ID, state)
			})
		},
	}
	cmd.Flags().BoolVar(&active, "active", false, "enable the site (publish its nginx vhost)")
	cmd.Flags().BoolVar(&inactive, "inactive", false, "disable the site (remove its nginx vhost)")
	return cmd
}
