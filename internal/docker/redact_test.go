package docker

import (
	"strings"
	"testing"
)

func TestRedactDSN(t *testing.T) {
	cases := []struct {
		name string
		dsn  string
		want string
	}{
		{
			name: "пароль заменяется",
			dsn:  "postgres://walrus:secret@127.0.0.1:5432/postgres",
			want: "postgres://walrus:xxxxx@127.0.0.1:5432/postgres",
		},
		{
			name: "без пароля строка не меняется",
			dsn:  "postgres://walrus@127.0.0.1:5432/postgres",
			want: "postgres://walrus@127.0.0.1:5432/postgres",
		},
		{
			name: "без пользователя строка не меняется",
			dsn:  "postgres://127.0.0.1:5432/postgres",
			want: "postgres://127.0.0.1:5432/postgres",
		},
		{
			name: "невалидный DSN без userinfo возвращается как есть",
			dsn:  "://bad",
			want: "://bad",
		},
		{
			name: "невалидный порт: пароль всё равно маскируется",
			dsn:  "postgres://user:secret@127.0.0.1:notaport/postgres",
			want: "postgres://user:xxxxx@127.0.0.1:notaport/postgres",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := redactDSN(c.dsn); got != c.want {
				t.Fatalf("redactDSN(%q) = %q, ожидалось %q", c.dsn, got, c.want)
			}
		})
	}

	// Главное свойство: исходный пароль не должен попадать в текст ошибки.
	got := redactDSN("postgres://walrus:supersecret@db:5432/postgres")
	if strings.Contains(got, "supersecret") {
		t.Fatalf("пароль не замаскирован: %q", got)
	}
}
