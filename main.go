package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/getlantern/systray"
	"golang.org/x/sys/windows"
)

var (
	user32                         = windows.NewLazySystemDLL("user32.dll")
	procSetWindowsHookEx           = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx        = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx             = user32.NewProc("CallNextHookEx")
	procGetMessage                 = user32.NewProc("GetMessageW")
	procGetAsyncKeyState           = user32.NewProc("GetAsyncKeyState")
	procSendInput                  = user32.NewProc("SendInput")
	procOpenClipboard              = user32.NewProc("OpenClipboard")
	procCloseClipboard             = user32.NewProc("CloseClipboard")
	procGetClipboardData           = user32.NewProc("GetClipboardData")
	procSetClipboardData           = user32.NewProc("SetClipboardData")
	procEmptyClipboard             = user32.NewProc("EmptyClipboard")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardSequenceNumber = user32.NewProc("GetClipboardSequenceNumber")

	shell32              = windows.NewLazySystemDLL("shell32.dll")
	procShell_NotifyIcon = shell32.NewProc("Shell_NotifyIconW")

	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalLock      = kernel32.NewProc("GlobalLock")
	procGlobalUnlock    = kernel32.NewProc("GlobalUnlock")
	procGlobalAlloc     = kernel32.NewProc("GlobalAlloc")
	procGlobalFree      = kernel32.NewProc("GlobalFree")
	procGetModuleHandle = kernel32.NewProc("GetModuleHandleW")
	procGetLastError    = kernel32.NewProc("GetLastError")
)

const (
	GMEM_MOVEABLE = 0x0002
)

const (
	WH_KEYBOARD_LL = 13
	WM_KEYDOWN     = 0x0100
	CF_UNICODETEXT = 13

	INPUT_KEYBOARD    = 1
	KEYEVENTF_UNICODE = 0x0004
	KEYEVENTF_KEYUP   = 0x0002

	VK_CONTROL = 0x11
	VK_SHIFT   = 0x10
	VK_ALT     = 0x12
	VK_ESCAPE  = 0x1B

	NIM_MODIFY    = 0x00000001
	NIF_INFO      = 0x00000010
	NIF_ICON      = 0x00000002
	NIF_TIP       = 0x00000004
	NIIF_INFO     = 0x00000001
	NOTIFYICON_V3 = 3
)

type KBDLLHOOKSTRUCT struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

// Правильная структура для x64 Windows
type KEYBDINPUT struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type INPUT struct {
	Type    uint32
	_       uint32 // padding для выравнивания на x64
	Ki      KEYBDINPUT
	_pad    [8]byte // padding до 40 байт (размер MOUSEINPUT больше KEYBDINPUT)
}

// Config structure for settings
type Config struct {
	Hotkey struct {
		Ctrl  bool   `json:"ctrl"`
		Shift bool   `json:"shift"`
		Alt   bool   `json:"alt"`
		Key   string `json:"key"`
	} `json:"hotkey"`
	HistorySize   int  `json:"history_size"`
	Notifications bool `json:"notifications"`
	TypeDelayMs   int  `json:"type_delay_ms"`
}

// HistoryData for persistent storage
type HistoryData struct {
	Items []string `json:"items"`
}

// NOTIFYICONDATAW for balloon notifications
type NOTIFYICONDATAW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

var (
	enabled      int32 = 1
	typing       int32 = 0
	interrupted  int32 = 0
	hookHandle   uintptr
	menuItem     *systray.MenuItem
	logFile      *os.File
	history      []string
	historyItems []*systray.MenuItem
	historyMu    sync.Mutex
	lastClip     string
	config       Config
	notifyHwnd   uintptr
)

func log(format string, args ...interface{}) {
	if logFile != nil {
		msg := fmt.Sprintf("[%s] %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
		logFile.WriteString(msg)
		logFile.Sync()
	}
}

func getExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func getDefaultConfig() Config {
	var cfg Config
	cfg.Hotkey.Ctrl = true
	cfg.Hotkey.Shift = true
	cfg.Hotkey.Alt = false
	cfg.Hotkey.Key = "V"
	cfg.HistorySize = 5
	cfg.Notifications = true
	cfg.TypeDelayMs = 10 // 10ms между символами для быстрой отмены
	return cfg
}

func loadConfig() Config {
	cfg := getDefaultConfig()
	path := filepath.Join(getExeDir(), "config.json")

	data, err := os.ReadFile(path)
	if err != nil {
		log("Config not found, creating default")
		saveConfig(cfg)
		return cfg
	}

	if err := json.Unmarshal(data, &cfg); err != nil {
		log("Failed to parse config: %v", err)
		return getDefaultConfig()
	}

	log("Config loaded: hotkey=%s, history_size=%d, notifications=%v",
		formatHotkey(cfg), cfg.HistorySize, cfg.Notifications)
	return cfg
}

func saveConfig(cfg Config) {
	path := filepath.Join(getExeDir(), "config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		log("Failed to marshal config: %v", err)
		return
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		log("Failed to save config: %v", err)
	}
}

func formatHotkey(cfg Config) string {
	parts := []string{}
	if cfg.Hotkey.Ctrl {
		parts = append(parts, "Ctrl")
	}
	if cfg.Hotkey.Shift {
		parts = append(parts, "Shift")
	}
	if cfg.Hotkey.Alt {
		parts = append(parts, "Alt")
	}
	parts = append(parts, cfg.Hotkey.Key)
	return strings.Join(parts, "+")
}

func getVKCode(key string) uint32 {
	key = strings.ToUpper(key)
	if len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' {
		return uint32(key[0])
	}
	// Support some special keys
	switch key {
	case "F1":
		return 0x70
	case "F2":
		return 0x71
	case "F3":
		return 0x72
	case "F4":
		return 0x73
	case "F5":
		return 0x74
	case "F6":
		return 0x75
	case "F7":
		return 0x76
	case "F8":
		return 0x77
	case "F9":
		return 0x78
	case "F10":
		return 0x79
	case "F11":
		return 0x7A
	case "F12":
		return 0x7B
	}
	return 0x56 // Default to V
}

func loadHistory() {
	path := filepath.Join(getExeDir(), "history.json")
	data, err := os.ReadFile(path)
	if err != nil {
		log("No history file found")
		return
	}

	var histData HistoryData
	if err := json.Unmarshal(data, &histData); err != nil {
		log("Failed to parse history: %v", err)
		return
	}

	historyMu.Lock()
	history = histData.Items
	if len(history) > config.HistorySize {
		history = history[:config.HistorySize]
	}
	historyMu.Unlock()
	log("Loaded %d history items", len(history))
}

func saveHistory() {
	historyMu.Lock()
	histData := HistoryData{Items: history}
	historyMu.Unlock()

	path := filepath.Join(getExeDir(), "history.json")
	data, err := json.MarshalIndent(histData, "", "  ")
	if err != nil {
		log("Failed to marshal history: %v", err)
		return
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		log("Failed to save history: %v", err)
	}
}

func resetInterrupt() {
	atomic.StoreInt32(&interrupted, 0)
}

func setInterrupted() {
	if atomic.CompareAndSwapInt32(&interrupted, 0, 1) {
		log("Interrupt flag set")
	}
}

func isInterrupted() bool {
	return atomic.LoadInt32(&interrupted) == 1
}

// startEscapeMonitor запускает быстрый polling для Escape
func startEscapeMonitor() {
	go func() {
		for atomic.LoadInt32(&typing) == 1 {
			if isKeyDown(VK_ESCAPE) {
				setInterrupted()
				return
			}
			time.Sleep(1 * time.Millisecond)
		}
	}()
}

func showNotification(title, message string) {
	if !config.Notifications {
		return
	}

	var nid NOTIFYICONDATAW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.UFlags = NIF_INFO
	nid.DwInfoFlags = NIIF_INFO
	nid.UVersion = NOTIFYICON_V3

	// Copy title
	titleRunes := utf16.Encode([]rune(title))
	for i := 0; i < len(titleRunes) && i < 63; i++ {
		nid.SzInfoTitle[i] = titleRunes[i]
	}

	// Copy message
	msgRunes := utf16.Encode([]rune(message))
	for i := 0; i < len(msgRunes) && i < 255; i++ {
		nid.SzInfo[i] = msgRunes[i]
	}

	procShell_NotifyIcon.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nid)))
	log("Notification shown: %s - %s", title, message)
}

func main() {
	// Load config first
	config = loadConfig()

	var err error
	logPath := filepath.Join(getExeDir(), "clipboard-typer.log")
	logFile, err = os.Create(logPath)
	if err == nil {
		defer logFile.Close()
	}
	log("=== Starting PasTyper ===")
	log("sizeof(INPUT) = %d", unsafe.Sizeof(INPUT{}))
	log("sizeof(KEYBDINPUT) = %d", unsafe.Sizeof(KEYBDINPUT{}))

	// Initialize history items slice
	historyItems = make([]*systray.MenuItem, config.HistorySize)

	systray.Run(onReady, onExit)
}

func onReady() {
	log("onReady called")
	systray.SetIcon(getIcon())
	systray.SetTitle("PasTyper")
	systray.SetTooltip(fmt.Sprintf("PasTyper - %s", formatHotkey(config)))

	menuItem = systray.AddMenuItem("✓ Включено", "Включить/выключить")
	systray.AddSeparator()

	// История буфера обмена
	mHistory := systray.AddMenuItem("История", "")
	mHistory.Disable()
	for i := 0; i < config.HistorySize; i++ {
		historyItems[i] = systray.AddMenuItem("", "Кликните чтобы ввести")
		historyItems[i].Hide()
	}

	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Выход", "Закрыть программу")

	// Load saved history
	loadHistory()
	updateHistoryMenu()

	go keyboardHook()
	go clipboardMonitor()
	log("Keyboard hook goroutine started")

	go func() {
		for {
			select {
			case <-menuItem.ClickedCh:
				toggleEnabled()
			case <-mQuit.ClickedCh:
				log("Quit requested")
				systray.Quit()
				return
			default:
				// Check history item clicks dynamically
				for i := 0; i < config.HistorySize; i++ {
					select {
					case <-historyItems[i].ClickedCh:
						go typeFromHistory(i)
					default:
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}()
}

func clipboardMonitor() {
	var lastSeq uintptr
	for {
		time.Sleep(300 * time.Millisecond)

		// Проверяем изменился ли буфер без его открытия
		seq, _, _ := procGetClipboardSequenceNumber.Call()
		if seq == lastSeq {
			continue
		}
		lastSeq = seq

		// Буфер изменился - читаем
		text := getClipboardText()
		if text != "" && text != lastClip {
			lastClip = text
			addToHistory(text)
		}
	}
}

func addToHistory(text string) {
	historyMu.Lock()
	defer historyMu.Unlock()

	// Проверяем нет ли уже такого в истории
	for i, h := range history {
		if h == text {
			// Перемещаем наверх
			history = append([]string{text}, append(history[:i], history[i+1:]...)...)
			updateHistoryMenu()
			go saveHistory()
			return
		}
	}

	// Добавляем в начало
	history = append([]string{text}, history...)
	if len(history) > config.HistorySize {
		history = history[:config.HistorySize]
	}
	updateHistoryMenu()
	go saveHistory()
}

func updateHistoryMenu() {
	for i := 0; i < config.HistorySize; i++ {
		if i < len(history) {
			// Обрезаем для отображения
			display := history[i]
			if len(display) > 40 {
				display = display[:37] + "..."
			}
			// Убираем переносы строк
			for j, c := range display {
				if c == '\n' || c == '\r' {
					display = display[:j] + "..."
					break
				}
			}
			historyItems[i].SetTitle(fmt.Sprintf("%d: %s", i+1, display))
			historyItems[i].Show()
		} else {
			historyItems[i].Hide()
		}
	}
}

func typeFromHistory(index int) {
	historyMu.Lock()
	if index >= len(history) {
		historyMu.Unlock()
		return
	}
	text := history[index]
	historyMu.Unlock()

	// Копируем в буфер обмена
	setClipboardText(text)
	lastClip = text // чтобы не добавлять повторно в историю

	if !atomic.CompareAndSwapInt32(&typing, 0, 1) {
		return
	}
	defer atomic.StoreInt32(&typing, 0)

	// Сбрасываем флаг прерывания и запускаем мониторинг
	resetInterrupt()
	startEscapeMonitor()

	time.Sleep(300 * time.Millisecond) // Даём время закрыться меню

	runes := []rune(text)
	typed := 0
	delay := time.Duration(config.TypeDelayMs) * time.Millisecond
	for i, r := range runes {
		if isInterrupted() {
			log("History typing interrupted by Escape after %d chars", i)
			showNotification("Прервано", fmt.Sprintf("Введено %d из %d символов", i, len(runes)))
			return
		}
		typeChar(r)
		typed++
		time.Sleep(delay)
	}
	showNotification("Готово", fmt.Sprintf("Введено %d символов", typed))
}

func setClipboardText(text string) {
	utf16Text := utf16.Encode([]rune(text + "\x00"))
	size := len(utf16Text) * 2

	hMem, _, _ := procGlobalAlloc.Call(GMEM_MOVEABLE, uintptr(size))
	if hMem == 0 {
		return
	}

	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return
	}

	for i, c := range utf16Text {
		*(*uint16)(unsafe.Pointer(ptr + uintptr(i*2))) = c
	}
	procGlobalUnlock.Call(hMem)

	ret, _, _ := procOpenClipboard.Call(0)
	if ret == 0 {
		procGlobalFree.Call(hMem)
		return
	}

	procEmptyClipboard.Call()
	procSetClipboardData.Call(CF_UNICODETEXT, hMem)
	procCloseClipboard.Call()
}

func onExit() {
	log("onExit called")
	if hookHandle != 0 {
		procUnhookWindowsHookEx.Call(hookHandle)
	}
}

func toggleEnabled() {
	if atomic.LoadInt32(&enabled) == 1 {
		atomic.StoreInt32(&enabled, 0)
		menuItem.SetTitle("  Выключено")
		systray.SetTooltip("PasTyper - ВЫКЛЮЧЕНО")
		log("Disabled")
	} else {
		atomic.StoreInt32(&enabled, 1)
		menuItem.SetTitle("✓ Включено")
		systray.SetTooltip(fmt.Sprintf("PasTyper - %s", formatHotkey(config)))
		log("Enabled")
	}
}

func isKeyDown(vk int) bool {
	ret, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return ret&0x8000 != 0
}

func keyboardProc(nCode int, wParam uintptr, lParam uintptr) uintptr {
	if nCode >= 0 && wParam == WM_KEYDOWN {
		kb := (*KBDLLHOOKSTRUCT)(unsafe.Pointer(lParam))

		// Escape прерывает ввод мгновенно
		if kb.VkCode == VK_ESCAPE && atomic.LoadInt32(&typing) == 1 {
			setInterrupted()
			log("Escape pressed - interrupt signal sent")
		}

		ctrl := isKeyDown(VK_CONTROL)
		shift := isKeyDown(VK_SHIFT)
		alt := isKeyDown(VK_ALT)

		targetVK := getVKCode(config.Hotkey.Key)

		if kb.VkCode == targetVK && (ctrl || shift || alt) {
			log("%s pressed: Ctrl=%v Shift=%v Alt=%v enabled=%d typing=%d",
				config.Hotkey.Key, ctrl, shift, alt, atomic.LoadInt32(&enabled), atomic.LoadInt32(&typing))
		}

		// Check if hotkey matches config
		ctrlMatch := config.Hotkey.Ctrl == ctrl
		shiftMatch := config.Hotkey.Shift == shift
		altMatch := config.Hotkey.Alt == alt

		if kb.VkCode == targetVK && ctrlMatch && shiftMatch && altMatch {
			if atomic.LoadInt32(&enabled) == 1 && atomic.LoadInt32(&typing) == 0 {
				log("Triggering typeClipboard")
				go typeClipboard()
				return 1
			}
		}
	}

	ret, _, _ := procCallNextHookEx.Call(hookHandle, uintptr(nCode), wParam, lParam)
	return ret
}

func keyboardHook() {
	modHandle, _, _ := procGetModuleHandle.Call(0)
	log("Module handle: %v", modHandle)

	hookHandle, _, err := procSetWindowsHookEx.Call(
		WH_KEYBOARD_LL,
		windows.NewCallback(keyboardProc),
		modHandle,
		0,
	)
	log("Hook handle: %v, err: %v", hookHandle, err)

	if hookHandle == 0 {
		log("Failed to set hook!")
		return
	}

	log("Hook installed, starting message loop")

	var msg struct {
		Hwnd    uintptr
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      struct{ X, Y int32 }
	}

	for {
		ret, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if ret == 0 || int32(ret) == -1 {
			log("Message loop ended: ret=%v", ret)
			break
		}
	}
}

func getClipboardText() string {
	log("getClipboardText called")

	ret, _, _ := procIsClipboardFormatAvailable.Call(CF_UNICODETEXT)
	if ret == 0 {
		log("Clipboard format not available")
		return ""
	}

	ret, _, err := procOpenClipboard.Call(0)
	if ret == 0 {
		log("Failed to open clipboard: %v", err)
		return ""
	}
	defer procCloseClipboard.Call()

	handle, _, _ := procGetClipboardData.Call(CF_UNICODETEXT)
	if handle == 0 {
		log("Failed to get clipboard data")
		return ""
	}

	ptr, _, _ := procGlobalLock.Call(handle)
	if ptr == 0 {
		log("Failed to lock global memory")
		return ""
	}
	defer procGlobalUnlock.Call(handle)

	var utf16Chars []uint16
	for i := 0; ; i++ {
		char := *(*uint16)(unsafe.Pointer(ptr + uintptr(i*2)))
		if char == 0 {
			break
		}
		utf16Chars = append(utf16Chars, char)
	}

	text := string(utf16.Decode(utf16Chars))
	log("Got clipboard text: %d chars", len(text))
	return text
}

func typeClipboard() {
	log("typeClipboard started")

	if !atomic.CompareAndSwapInt32(&typing, 0, 1) {
		log("Already typing, skipping")
		return
	}
	defer atomic.StoreInt32(&typing, 0)

	// Сбрасываем флаг прерывания и запускаем мониторинг
	resetInterrupt()
	startEscapeMonitor()

	text := getClipboardText()
	if text == "" {
		log("Empty clipboard")
		return
	}

	// Ждём пока пользователь отпустит Ctrl, Shift и Alt
	for i := 0; i < 50; i++ {
		if !isKeyDown(VK_CONTROL) && !isKeyDown(VK_SHIFT) && !isKeyDown(VK_ALT) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	log("Starting to type %d chars", len([]rune(text)))

	start := time.Now()
	runes := []rune(text)
	typed := 0

	delay := time.Duration(config.TypeDelayMs) * time.Millisecond
	for i, r := range runes {
		if isInterrupted() {
			log("Typing interrupted by Escape after %d chars", i)
			showNotification("Прервано", fmt.Sprintf("Введено %d из %d символов", i, len(runes)))
			return
		}
		typeChar(r)
		typed++
		time.Sleep(delay)
	}
	log("Typing done in %v", time.Since(start))
	showNotification("Готово", fmt.Sprintf("Введено %d символов", typed))
}

func typeChar(r rune) uintptr {
	var inputs [2]INPUT

	// Key down
	inputs[0].Type = INPUT_KEYBOARD
	inputs[0].Ki.WScan = uint16(r)
	inputs[0].Ki.DwFlags = KEYEVENTF_UNICODE

	// Key up
	inputs[1].Type = INPUT_KEYBOARD
	inputs[1].Ki.WScan = uint16(r)
	inputs[1].Ki.DwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP

	size := unsafe.Sizeof(inputs[0])
	ret, _, _ := procSendInput.Call(
		2,
		uintptr(unsafe.Pointer(&inputs[0])),
		size,
	)

	return ret
}

func getIcon() []byte {
	// Generate clipboard icon programmatically
	// 16x16 32-bit BGRA format
	// Design: brown clipboard board with white paper and gray clip

	const (
		T = 0x00000000 // Transparent
		B = 0xFF5A4A3A // Board (brown)
		W = 0xFFFFFFFF // White (paper)
		G = 0xFF808080 // Gray (clip/border)
		D = 0xFF606060 // Dark gray (clip detail)
	)

	// Icon design (bottom to top, as BMP stores rows bottom-up)
	pixels := [16][16]uint32{
		{T, T, T, T, T, T, T, T, T, T, T, T, T, T, T, T}, // Row 15 (bottom)
		{T, T, T, B, B, B, B, B, B, B, B, B, B, T, T, T}, // Row 14
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 13
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 12
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 11
		{T, T, T, B, W, G, G, G, G, G, G, W, B, T, T, T}, // Row 10 (text line)
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 9
		{T, T, T, B, W, G, G, G, G, G, W, W, B, T, T, T}, // Row 8 (text line)
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 7
		{T, T, T, B, W, G, G, G, G, W, W, W, B, T, T, T}, // Row 6 (text line)
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 5
		{T, T, T, B, W, W, W, W, W, W, W, W, B, T, T, T}, // Row 4
		{T, T, T, B, B, B, G, G, G, G, B, B, B, T, T, T}, // Row 3 (clip base)
		{T, T, T, T, T, T, G, D, D, G, T, T, T, T, T, T}, // Row 2 (clip top)
		{T, T, T, T, T, T, G, D, D, G, T, T, T, T, T, T}, // Row 1 (clip top)
		{T, T, T, T, T, T, T, G, G, T, T, T, T, T, T, T}, // Row 0 (top)
	}

	// ICO header
	header := []byte{
		0x00, 0x00, // Reserved
		0x01, 0x00, // ICO type
		0x01, 0x00, // 1 image
		0x10,       // Width: 16
		0x10,       // Height: 16
		0x00,       // Colors (0 = no palette)
		0x00,       // Reserved
		0x01, 0x00, // Color planes
		0x20, 0x00, // Bits per pixel (32)
		0x68, 0x04, 0x00, 0x00, // Image size (1128 bytes)
		0x16, 0x00, 0x00, 0x00, // Offset to image data (22)
	}

	// BMP info header
	bmpHeader := []byte{
		0x28, 0x00, 0x00, 0x00, // Header size (40)
		0x10, 0x00, 0x00, 0x00, // Width (16)
		0x20, 0x00, 0x00, 0x00, // Height (32 = 16*2 for XOR+AND)
		0x01, 0x00, // Planes (1)
		0x20, 0x00, // Bits per pixel (32)
		0x00, 0x00, 0x00, 0x00, // Compression (none)
		0x00, 0x04, 0x00, 0x00, // Image size
		0x00, 0x00, 0x00, 0x00, // X pixels per meter
		0x00, 0x00, 0x00, 0x00, // Y pixels per meter
		0x00, 0x00, 0x00, 0x00, // Colors used
		0x00, 0x00, 0x00, 0x00, // Important colors
	}

	// Build pixel data (BGRA, bottom-up)
	pixelData := make([]byte, 0, 16*16*4)
	for y := 15; y >= 0; y-- {
		for x := 0; x < 16; x++ {
			p := pixels[y][x]
			pixelData = append(pixelData,
				byte(p>>0),  // B
				byte(p>>8),  // G
				byte(p>>16), // R
				byte(p>>24), // A
			)
		}
	}

	// AND mask (all zeros = opaque where alpha allows)
	andMask := make([]byte, 64)

	// Combine all parts
	result := make([]byte, 0, len(header)+len(bmpHeader)+len(pixelData)+len(andMask))
	result = append(result, header...)
	result = append(result, bmpHeader...)
	result = append(result, pixelData...)
	result = append(result, andMask...)

	return result
}
