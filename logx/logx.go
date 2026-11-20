// Package logx содержит небольшие помощники для уровня [DEBUG] поверх
// стандартного логгера. Обычные сообщения по-прежнему пишутся через log.*.
package logx

import (
	"fmt"
	"log"

	"turanga/config"
)

func debugEnabled() bool {
	cfg := config.GetConfig()
	return cfg != nil && cfg.Debug
}

func writeDebug(calldepth int, message string) {
	// calldepth указывает на вызывающий код, чтобы в логе был файл/строка
	// настоящего сообщения, а не этого помощника.
	_ = log.Output(calldepth, "[DEBUG] "+message)
}

// Debugf пишет сообщение только при debug=true в глобальной конфигурации.
func Debugf(format string, args ...any) {
	if !debugEnabled() {
		return
	}
	writeDebug(4, fmt.Sprintf(format, args...))
}

// DebugfWith пишет сообщение, если переданный флаг включён. Используется там,
// где под рукой есть конкретный *config.Config, а не глобальный.
func DebugfWith(enabled bool, format string, args ...any) {
	if !enabled {
		return
	}
	writeDebug(3, fmt.Sprintf(format, args...))
}

// Debugln — аналог Debugf для log.Println.
func Debugln(args ...any) {
	if !debugEnabled() {
		return
	}
	writeDebug(4, fmt.Sprintln(args...))
}

// DebuglnWith — аналог DebugfWith для log.Println.
func DebuglnWith(enabled bool, args ...any) {
	if !enabled {
		return
	}
	writeDebug(3, fmt.Sprintln(args...))
}
