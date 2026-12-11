package cli

import (
	"fmt"
	"os"
	"strings"
)

// readonlyEnv помечает CLI внутри диагностической вкладки walrus-web. Вкладка
// работает под отдельным HOME, поэтому у неё своя БД состояния, а стенд —
// общий. Запуск оттуда открыл бы вторую активную сессию в обход инварианта
// sessions_single_active_idx и сломал бы стенд двум сценариям сразу.
const readonlyEnv = "WALRUS_READONLY"

// readonlyMode включается только явным значением: пустая строка и мусор
// трактуются как обычный режим, чтобы переменная окружения не отключала
// сценарии случайно.
func readonlyMode() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(readonlyEnv))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// rejectReadonly стоит до открытия БД и Docker: в диагностической вкладке
// сценарий не должен даже начать менять стенд.
func rejectReadonly(command string) error {
	if !readonlyMode() {
		return nil
	}
	return fmt.Errorf(
		"%s недоступна в диагностической вкладке: у неё своя БД состояния, а стенд общий. "+
			"Запускайте сценарии из веб-интерфейса или CLI на хосте",
		command,
	)
}
