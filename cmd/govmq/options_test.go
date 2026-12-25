package main

import "testing"

func TestLegacyCommandOptions(t *testing.T) {
	for _, fixture := range []struct {
		args []string
		want commandOptions
	}{
		{nil, commandOptions{Name: "serve"}},
		{[]string{"run", "--host", "127.0.0.1", "--port", "28020"}, commandOptions{Name: "run", Host: "127.0.0.1", Port: "28020"}},
		{[]string{"serve", "-H", "::1", "-p", "28021"}, commandOptions{Name: "serve", Host: "::1", Port: "28021"}},
		{[]string{"run", "--host=[::1]", "--port=28022"}, commandOptions{Name: "run", Host: "[::1]", Port: "28022"}},
		{[]string{"run", "-H127.0.0.1", "-p28023"}, commandOptions{Name: "run", Host: "127.0.0.1", Port: "28023"}},
		{[]string{"notify:work", "--once"}, commandOptions{Name: "notify:work", Once: true}},
		{[]string{"worker", "--once"}, commandOptions{Name: "worker", Once: true}},
		{[]string{"app:init"}, commandOptions{Name: "app:init"}},
		{[]string{"--help"}, commandOptions{Name: "serve", Help: true}},
	} {
		o, err := parseCommand(fixture.args)
		if err != nil || o != fixture.want {
			t.Fatal(fixture.args, o, err)
		}
	}
	for _, args := range [][]string{{"unknown"}, {"worker", "--onc"}, {"run", "--port"}, {"run", "-p", "0"}, {"run", "-p", "65536"}, {"run", "-p", "1junk"}, {"init", "unexpected"}, {"run", "--root", "/tmp"}} {
		if _, err := parseCommand(args); err == nil {
			t.Fatal("invalid command silently accepted", args)
		}
	}
	for _, fixture := range []struct {
		o    commandOptions
		want string
	}{
		{commandOptions{}, "0.0.0.0:28019"},
		{commandOptions{Host: "::1"}, "[::1]:28019"},
		{commandOptions{Host: "[::1]", Port: "28020"}, "[::1]:28020"},
		{commandOptions{Port: "28021"}, "0.0.0.0:28021"},
	} {
		address, err := fixture.o.listenAddress("0.0.0.0:28019")
		if err != nil || address != fixture.want {
			t.Fatal(address, err)
		}
	}
}
