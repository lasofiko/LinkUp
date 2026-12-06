package repository

import "errors"

// Общие ошибки хранилищ. Реализации (postgres, memory) переводят
// технические сбои в эти категории, чтобы вызывающий код мог принять
// решение о повторе, не зная деталей драйвера.
var (
	// ErrTemporary — временный отказ хранилища: конфликт сериализации,
	// дедлок, обрыв соединения до commit, исчерпание пула соединений.
	// Транзакция гарантированно откачена, команду можно повторить.
	ErrTemporary = errors.New("temporary storage failure")

	// ErrCommitUnknown — commit не подтверждён: соединение оборвалось
	// во время COMMIT, и неизвестно, зафиксирована ли транзакция.
	// Слепой повтор команды недопустим: сначала нужно прочитать
	// актуальное состояние и убедиться, что изменение не применилось.
	ErrCommitUnknown = errors.New("commit outcome unknown")
)

// IsTemporary reports whether err is a temporary storage failure.
func IsTemporary(err error) bool {
	return errors.Is(err, ErrTemporary)
}

// IsCommitUnknown reports whether err means the commit outcome is unknown.
func IsCommitUnknown(err error) bool {
	return errors.Is(err, ErrCommitUnknown)
}
