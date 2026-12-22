package provider

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestNetOpsClient_VlanAndMembersAreIdempotent(t *testing.T) {
	f := newFakeFM(t)
	c := testClient(f)
	ctx := context.Background()
	ip := "10.1.1.1"

	for i := 0; i < 2; i++ { // the second create changes nothing
		if err := c.CreateVlan(ctx, ip, 100); err != nil {
			t.Fatalf("CreateVlan: %v", err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := c.VlanMembers(ctx, ip, 100, "trunk", "add", []string{"Ethernet1", "2"}); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
	view, err := c.GetDeviceVlans(ctx, ip)
	if err != nil {
		t.Fatal(err)
	}
	if !view.HasVlan(100) || strings.Join(view.MembersOf(100, "trunk"), ",") != "Ethernet1,Ethernet2" {
		t.Fatalf("view = %+v", view)
	}
	if err := c.VlanMembers(ctx, ip, 100, "trunk", "remove", []string{"Ethernet1", "Ethernet3"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := strings.Join(mustView(t, c, ip).MembersOf(100, "trunk"), ","); got != "Ethernet2" {
		t.Fatalf("members after remove = %s", got)
	}
}

func mustView(t *testing.T, c *APIClient, ip string) *DeviceVlans {
	t.Helper()
	v, err := c.GetDeviceVlans(context.Background(), ip)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNetOpsClient_SetMakesThePortsTheOnlyMembers(t *testing.T) {
	f := newFakeFM(t)
	c := testClient(f)
	ctx := context.Background()
	_ = c.CreateVlan(ctx, "10.1.1.1", 200)
	_ = c.VlanMembers(ctx, "10.1.1.1", 200, "access", "add", []string{"Ethernet1", "Ethernet2"})
	if err := c.VlanMembers(ctx, "10.1.1.1", 200, "access", "set", []string{"Ethernet2", "Ethernet3"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(mustView(t, c, "10.1.1.1").MembersOf(200, "access"), ","); got != "Ethernet2,Ethernet3" {
		t.Fatalf("members = %s", got)
	}
}

func TestNetOpsClient_RefusalsCarryTheSwitchReason(t *testing.T) {
	f := newFakeFM(t)
	c := testClient(f)
	ctx := context.Background()

	// A VLAN that does not exist cannot take members.
	err := c.VlanMembers(ctx, "10.1.1.1", 300, "trunk", "add", []string{"Ethernet1"})
	var apiErr *FMAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("want a 422 FMAPIError, got %v", err)
	}
	if !strings.Contains(err.Error(), "10.1.1.1: VLAN 300 does not exist") {
		t.Fatalf("the switch's reason is missing: %v", err)
	}

	_ = c.CreateVlan(ctx, "10.1.1.1", 300)
	err = c.VlanMembers(ctx, "10.1.1.1", 300, "trunk", "add", []string{"Ethernet9"})
	if err == nil || !strings.Contains(err.Error(), "No such port") {
		t.Fatalf("a missing port must be refused with its name, got %v", err)
	}

	_ = c.VlanMembers(ctx, "10.1.1.1", 300, "access", "add", []string{"Ethernet1"})
	err = c.DeleteVlan(ctx, "10.1.1.1", 300)
	if err == nil || !strings.Contains(err.Error(), "still used by") {
		t.Fatalf("a VLAN in use must not be deleted, got %v", err)
	}
}

func TestNetOpsClient_UnknownDeviceIsNotFound(t *testing.T) {
	f := newFakeFM(t)
	c := testClient(f)
	if _, err := c.GetDeviceVlans(context.Background(), "10.9.9.9"); !isFMNotFound(err) {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestNetOpsClient_OlderFMBareBooleans(t *testing.T) {
	f := newFakeFM(t)
	c := testClient(f)
	ctx := context.Background()
	f.override(http.MethodPost, "/netops/10.1.1.1", http.StatusOK, "true")
	if err := c.CreateVlan(ctx, "10.1.1.1", 10); err != nil {
		t.Fatalf("bare true is success: %v", err)
	}
	f.override(http.MethodPost, "/netops/10.1.1.1", http.StatusOK, "false")
	err := c.CreateVlan(ctx, "10.1.1.1", 10)
	if err == nil || !strings.Contains(err.Error(), "no reason") {
		t.Fatalf("bare false is a failure that says why it cannot say why, got %v", err)
	}
}

func TestPortMatches(t *testing.T) {
	cases := []struct {
		given, device string
		want          bool
	}{
		{"Ethernet1", "Ethernet1", true},
		{"ethernet1", "Ethernet1", true},
		{"1", "Ethernet1", true},
		{"1", "swp1", true},
		{"1", "Ethernet10", false},
		{"Ethernet1", "Ethernet2", false},
		{"bond1", "bond1", true},
	}
	for _, c := range cases {
		if got := portMatches(c.given, c.device); got != c.want {
			t.Errorf("portMatches(%q, %q) = %v, want %v", c.given, c.device, got, c.want)
		}
	}
}

func TestDifference(t *testing.T) {
	got := difference([]string{"1", "Ethernet2", "Ethernet3"}, []string{"Ethernet1", "Ethernet3"})
	if strings.Join(got, ",") != "Ethernet2" {
		t.Fatalf("difference = %v", got)
	}
}
