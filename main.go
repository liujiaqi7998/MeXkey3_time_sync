//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	targetVID  = "303A"
	targetPID  = "0030"
	targetHost = "172.16.8.1"
	targetPort = 22

	serviceName = "MeXkey3TimeSync"
	logDirName  = "logs"
	logFileName = "MeXkey3TimeSync.log"

	maxLogSizeBytes = 10 * 1024 * 1024
	maxLogBackups   = 5

	wmClose        = 0x0010
	wmDestroy      = 0x0002
	wmDeviceChange = 0x0219

	dbtDeviceArrival         = 0x8000
	dbtDeviceRemoveComplete  = 0x8004
	dbtDevtypDeviceInterface = 0x00000005

	deviceNotifyWindowHandle = 0x00000000
	digcfPresent             = 0x00000002
	digcfDeviceInterface     = 0x00000010
	errorNoMoreItems         = syscall.Errno(259)
	errorClassAlreadyExists  = syscall.Errno(1410)
	messageWindowClass       = "MeXkey3TimeSyncWindow"

	serviceControlStop        = 0x00000001
	serviceControlInterrogate = 0x00000004
	serviceControlShutdown    = 0x00000005

	serviceAcceptedStop     = 0x00000001
	serviceAcceptedShutdown = 0x00000004

	serviceStateStopped      = 0x00000001
	serviceStateStartPending = 0x00000002
	serviceStateStopPending  = 0x00000003
	serviceStateRunning      = 0x00000004
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	setupapi = syscall.NewLazyDLL("setupapi.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procCreateWindowExW              = user32.NewProc("CreateWindowExW")
	procDefWindowProcW               = user32.NewProc("DefWindowProcW")
	procDestroyWindow                = user32.NewProc("DestroyWindow")
	procDispatchMessageW             = user32.NewProc("DispatchMessageW")
	procGetMessageW                  = user32.NewProc("GetMessageW")
	procPostMessageW                 = user32.NewProc("PostMessageW")
	procPostQuitMessage              = user32.NewProc("PostQuitMessage")
	procRegisterClassExW             = user32.NewProc("RegisterClassExW")
	procRegisterDeviceNotificationW  = user32.NewProc("RegisterDeviceNotificationW")
	procTranslateMessage             = user32.NewProc("TranslateMessage")
	procUnregisterDeviceNotification = user32.NewProc("UnregisterDeviceNotification")

	procGetModuleHandleW                 = kernel32.NewProc("GetModuleHandleW")
	procSetupDiDestroyDeviceInfoList     = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
	procSetupDiEnumDeviceInterfaces      = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetClassDevsW             = setupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiGetDeviceInterfaceDetailW = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")

	procRegisterServiceCtrlHandlerExW = advapi32.NewProc("RegisterServiceCtrlHandlerExW")
	procSetServiceStatus              = advapi32.NewProc("SetServiceStatus")
	procStartServiceCtrlDispatcherW   = advapi32.NewProc("StartServiceCtrlDispatcherW")

	guidDevInterfaceUSBDevice = guid{
		Data1: 0xA5DCBF10,
		Data2: 0x6530,
		Data3: 0x11D2,
		Data4: [8]byte{0x90, 0x1F, 0x00, 0xC0, 0x4F, 0xB9, 0x51, 0xED},
	}

	globalWatcher       *deviceWatcher
	globalService       *windowsService
	globalLogger        *log.Logger
	windowProcCallback  = syscall.NewCallback(windowProc)
	serviceMainCallback = syscall.NewCallback(serviceMain)
	serviceCtrlCallback = syscall.NewCallback(serviceCtrlHandler)
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type point struct {
	X int32
	Y int32
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type devBroadcastDeviceInterface struct {
	Size       uint32
	DeviceType uint32
	Reserved   uint32
	ClassGuid  guid
	Name       uint16
}

type devBroadcastHdr struct {
	Size       uint32
	DeviceType uint32
	Reserved   uint32
}

type spDeviceInterfaceData struct {
	Size           uint32
	InterfaceClass guid
	Flags          uint32
	Reserved       uintptr
}

type spDeviceInterfaceDetailData struct {
	Size       uint32
	DevicePath uint16
}

type serviceTableEntry struct {
	ServiceName *uint16
	ServiceProc uintptr
}

type serviceStatus struct {
	ServiceType             uint32
	CurrentState            uint32
	ControlsAccepted        uint32
	Win32ExitCode           uint32
	ServiceSpecificExitCode uint32
	CheckPoint              uint32
	WaitHint                uint32
}

type deviceWatcher struct {
	logger        *log.Logger
	hwnd          uintptr
	notification  uintptr
	targetPattern string

	mu            sync.Mutex
	present       bool
	stopped       bool
	nextSyncID    uint64
	pendingSyncID uint64
	timer         *time.Timer
}

type windowsService struct {
	logger       *log.Logger
	statusHandle uintptr
	watcher      *deviceWatcher

	mu             sync.Mutex
	currentState   uint32
	currentAccepts uint32
	currentHint    uint32
	currentExit    uint32
}

type rotatingFileWriter struct {
	mu         sync.Mutex
	path       string
	maxSize    int64
	maxBackups int
	file       *os.File
	size       int64
}

func main() {
	serviceMode := flag.Bool("service", false, "run under Windows Service Control Manager")
	flag.Parse()

	logger, closeLog, err := newLogger(*serviceMode)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
	defer closeLog()
	globalLogger = logger

	if *serviceMode {
		err = runAsService(logger)
	} else {
		err = runAsConsole(logger)
	}
	if err != nil {
		logger.Printf("fatal error: %v", err)
		os.Exit(1)
	}
}

func runAsConsole(logger *log.Logger) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	watcher, err := newDeviceWatcher(logger)
	if err != nil {
		return err
	}
	defer watcher.close()

	globalWatcher = watcher
	defer func() { globalWatcher = nil }()

	if err := watcher.initializeState(); err != nil {
		logger.Printf("startup enumeration failed, waiting for future insert events: %v", err)
	}

	logger.Println("running in console mode")

	go func() {
		<-ctx.Done()
		logger.Println("console stop requested")
		watcher.requestExit()
	}()

	return watcher.run()
}

func runAsService(logger *log.Logger) error {
	name := syscall.StringToUTF16Ptr(serviceName)
	table := []serviceTableEntry{
		{ServiceName: name, ServiceProc: serviceMainCallback},
		{},
	}

	ret, _, err := procStartServiceCtrlDispatcherW.Call(uintptr(unsafe.Pointer(&table[0])))
	if ret != 0 {
		return nil
	}

	if errno, ok := err.(syscall.Errno); ok && errno == 1063 {
		return fmt.Errorf("%s must be started by Service Control Manager when -service is used", serviceName)
	}
	return fmt.Errorf("StartServiceCtrlDispatcherW: %w", err)
}

func serviceMain(_ uintptr, _ uintptr) uintptr {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	logger := globalLogger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}

	handle, _, err := procRegisterServiceCtrlHandlerExW.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(serviceName))),
		serviceCtrlCallback,
		0,
	)
	if handle == 0 {
		logger.Printf("RegisterServiceCtrlHandlerExW failed: %v", err)
		return 0
	}

	svc := &windowsService{
		logger:       logger,
		statusHandle: handle,
	}
	globalService = svc
	defer func() { globalService = nil }()

	svc.setStatus(serviceStateStartPending, 0, 1, 15000, 0)

	watcher, watcherErr := newDeviceWatcher(logger)
	if watcherErr != nil {
		logger.Printf("failed to initialize USB watcher: %v", watcherErr)
		svc.setStatus(serviceStateStopped, 0, 0, 0, 1)
		return 0
	}
	defer watcher.close()

	globalWatcher = watcher
	defer func() { globalWatcher = nil }()
	svc.watcher = watcher

	if err := watcher.initializeState(); err != nil {
		logger.Printf("startup enumeration failed, waiting for future insert events: %v", err)
	}

	logger.Printf("%s service started", serviceName)
	svc.setStatus(serviceStateRunning, serviceAcceptedStop|serviceAcceptedShutdown, 0, 0, 0)

	runErr := watcher.run()
	if runErr != nil {
		logger.Printf("message loop exited with error: %v", runErr)
		svc.setStatus(serviceStateStopped, 0, 0, 0, 1)
		return 0
	}

	logger.Printf("%s service stopped", serviceName)
	svc.setStatus(serviceStateStopped, 0, 0, 0, 0)
	return 0
}

func serviceCtrlHandler(control, _ uint32, _ uintptr, _ uintptr) uintptr {
	svc := globalService
	if svc == nil {
		return 0
	}

	switch control {
	case serviceControlInterrogate:
		svc.reportCurrentStatus()
	case serviceControlStop, serviceControlShutdown:
		svc.logger.Printf("service stop requested (control=%d)", control)
		svc.setStatus(serviceStateStopPending, 0, 1, 15000, 0)
		if svc.watcher != nil {
			svc.watcher.requestExit()
		}
	}

	return 0
}

func (s *windowsService) setStatus(state, accepted, checkpoint, waitHint, exitCode uint32) {
	if s == nil || s.statusHandle == 0 {
		return
	}

	s.mu.Lock()
	s.currentState = state
	s.currentAccepts = accepted
	s.currentHint = waitHint
	s.currentExit = exitCode
	s.mu.Unlock()

	status := serviceStatus{
		ServiceType:      0x00000010,
		CurrentState:     state,
		ControlsAccepted: accepted,
		Win32ExitCode:    exitCode,
		CheckPoint:       checkpoint,
		WaitHint:         waitHint,
	}
	procSetServiceStatus.Call(s.statusHandle, uintptr(unsafe.Pointer(&status)))
}

func (s *windowsService) reportCurrentStatus() {
	if s == nil {
		return
	}

	s.mu.Lock()
	state := s.currentState
	accepted := s.currentAccepts
	waitHint := s.currentHint
	exitCode := s.currentExit
	s.mu.Unlock()

	s.setStatus(state, accepted, 0, waitHint, exitCode)
}

func newLogger(serviceMode bool) (*log.Logger, func(), error) {
	exePath, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}

	logDir := filepath.Join(filepath.Dir(exePath), logDirName)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, nil, err
	}

	logPath := filepath.Join(logDir, logFileName)
	rotatingWriter, err := newRotatingFileWriter(logPath, maxLogSizeBytes, maxLogBackups)
	if err != nil {
		return nil, nil, err
	}

	var writer io.Writer = rotatingWriter
	if !serviceMode {
		writer = io.MultiWriter(os.Stdout, rotatingWriter)
	}

	logger := log.New(writer, "", log.LstdFlags|log.Lmicroseconds)
	closeFn := func() {
		_ = rotatingWriter.Close()
	}
	return logger, closeFn, nil
}

func newRotatingFileWriter(path string, maxSize int64, maxBackups int) (*rotatingFileWriter, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	return &rotatingFileWriter{
		path:       path,
		maxSize:    maxSize,
		maxBackups: maxBackups,
		file:       file,
		size:       info.Size(),
	}, nil
}

func (w *rotatingFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		return 0, os.ErrClosed
	}

	if w.maxSize > 0 && w.size+int64(len(p)) > w.maxSize {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}

	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		return nil
	}

	err := w.file.Close()
	w.file = nil
	w.size = 0
	return err
}

func (w *rotatingFileWriter) rotate() error {
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			return err
		}
		w.file = nil
	}

	for i := w.maxBackups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", w.path, i)
		dst := fmt.Sprintf("%s.%d", w.path, i+1)
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
			return err
		}
	}

	firstBackup := fmt.Sprintf("%s.1", w.path)
	if err := os.Remove(firstBackup); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(w.path, firstBackup); err != nil && !os.IsNotExist(err) {
		return err
	}

	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	w.file = file
	w.size = 0
	return nil
}

func newDeviceWatcher(logger *log.Logger) (*deviceWatcher, error) {
	instance, err := getModuleHandle()
	if err != nil {
		return nil, err
	}

	className := syscall.StringToUTF16Ptr(messageWindowClass)
	class := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   windowProcCallback,
		Instance:  instance,
		ClassName: className,
	}

	if ret, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&class))); ret == 0 && callErr != errorClassAlreadyExists {
		return nil, fmt.Errorf("RegisterClassExW: %w", callErr)
	}

	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0,
		0, 0, 0, 0,
		0,
		0,
		instance,
		0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("CreateWindowExW: %w", callErr)
	}

	filter := devBroadcastDeviceInterface{
		Size:       uint32(unsafe.Sizeof(devBroadcastDeviceInterface{})),
		DeviceType: dbtDevtypDeviceInterface,
		ClassGuid:  guidDevInterfaceUSBDevice,
	}

	notification, _, callErr := procRegisterDeviceNotificationW.Call(
		hwnd,
		uintptr(unsafe.Pointer(&filter)),
		deviceNotifyWindowHandle,
	)
	if notification == 0 {
		procDestroyWindow.Call(hwnd)
		return nil, fmt.Errorf("RegisterDeviceNotificationW: %w", callErr)
	}

	return &deviceWatcher{
		logger:        logger,
		hwnd:          hwnd,
		notification:  notification,
		targetPattern: strings.ToUpper(fmt.Sprintf("VID_%s&PID_%s", targetVID, targetPID)),
	}, nil
}

func (w *deviceWatcher) initializeState() error {
	present, err := w.targetPresent()
	if err != nil {
		return err
	}

	w.mu.Lock()
	w.present = present
	w.mu.Unlock()

	if present {
		w.logger.Println("target device is already present at startup, waiting for the next re-insert")
	} else {
		w.logger.Println("target device not present, waiting for insert events")
	}
	return nil
}

func (w *deviceWatcher) run() error {
	var message msg
	for {
		ret, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		switch int32(ret) {
		case -1:
			return err
		case 0:
			return nil
		default:
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
		}
	}
}

func (w *deviceWatcher) close() {
	w.mu.Lock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	notification := w.notification
	hwnd := w.hwnd
	w.notification = 0
	w.hwnd = 0
	w.stopped = true
	w.mu.Unlock()

	if notification != 0 {
		procUnregisterDeviceNotification.Call(notification)
	}
	if hwnd != 0 {
		procDestroyWindow.Call(hwnd)
	}
}

func (w *deviceWatcher) requestExit() {
	w.mu.Lock()
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
		w.pendingSyncID = 0
	}
	hwnd := w.hwnd
	w.mu.Unlock()

	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}

func (w *deviceWatcher) onWindowDestroyed(hwnd uintptr) {
	w.mu.Lock()
	if w.hwnd == hwnd {
		w.hwnd = 0
	}
	w.mu.Unlock()
}

func (w *deviceWatcher) refreshPresence(reason string) {
	present, err := w.targetPresent()
	if err != nil {
		w.logger.Printf("failed to enumerate target USB device on %s: %v", reason, err)
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stopped {
		return
	}

	switch {
	case present && !w.present:
		w.present = true
		w.scheduleSyncLocked(reason)
	case !present && w.present:
		w.present = false
		if w.timer != nil {
			if w.timer.Stop() {
				w.logger.Println("target device removed before delay elapsed, canceled pending sync")
			}
			w.timer = nil
			w.pendingSyncID = 0
		}
		w.logger.Println("target device removed")
	default:
		w.present = present
	}
}

func (w *deviceWatcher) scheduleSyncLocked(reason string) {
	if w.timer != nil {
		return
	}

	w.nextSyncID++
	syncID := w.nextSyncID
	w.pendingSyncID = syncID

	w.logger.Printf("target device inserted (%s), scheduling timestamp sync in 10 seconds", reason)
	w.timer = time.AfterFunc(10*time.Second, func() {
		w.fireSync(syncID)
	})
}

func (w *deviceWatcher) fireSync(syncID uint64) {
	w.mu.Lock()
	if w.stopped || !w.present || w.pendingSyncID != syncID {
		w.mu.Unlock()
		return
	}
	w.timer = nil
	w.pendingSyncID = 0
	w.mu.Unlock()

	if err := sendTimestamp(); err != nil {
		w.logger.Printf("timestamp UDP sync failed: %v", err)
		return
	}
	w.logger.Println("timestamp UDP sent successfully")
}

func (w *deviceWatcher) targetPresent() (bool, error) {
	paths, err := listPresentUSBInterfaces()
	if err != nil {
		return false, err
	}

	for _, path := range paths {
		if strings.Contains(strings.ToUpper(path), w.targetPattern) {
			return true, nil
		}
	}
	return false, nil
}

func sendTimestamp() error {
	message := []byte(fmt.Sprintf("timestamp=%d", time.Now().UTC().Unix()))
	conn, err := net.DialTimeout("udp", fmt.Sprintf("%s:%d", targetHost, targetPort), 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	_, err = conn.Write(message)
	return err
}

func listPresentUSBInterfaces() ([]string, error) {
	handle, _, err := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&guidDevInterfaceUSBDevice)),
		0,
		0,
		digcfPresent|digcfDeviceInterface,
	)
	if handle == 0 || handle == ^uintptr(0) {
		return nil, fmt.Errorf("SetupDiGetClassDevsW: %w", err)
	}
	defer procSetupDiDestroyDeviceInfoList.Call(handle)

	var paths []string
	for index := 0; ; index++ {
		data := spDeviceInterfaceData{Size: uint32(unsafe.Sizeof(spDeviceInterfaceData{}))}
		ret, _, enumErr := procSetupDiEnumDeviceInterfaces.Call(
			handle,
			0,
			uintptr(unsafe.Pointer(&guidDevInterfaceUSBDevice)),
			uintptr(index),
			uintptr(unsafe.Pointer(&data)),
		)
		if ret == 0 {
			if enumErr == errorNoMoreItems {
				break
			}
			return nil, fmt.Errorf("SetupDiEnumDeviceInterfaces(%d): %w", index, enumErr)
		}

		path, err := getDevicePath(handle, &data)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}

	return paths, nil
}

func getDevicePath(handle uintptr, data *spDeviceInterfaceData) (string, error) {
	var requiredSize uint32
	procSetupDiGetDeviceInterfaceDetailW.Call(
		handle,
		uintptr(unsafe.Pointer(data)),
		0,
		0,
		uintptr(unsafe.Pointer(&requiredSize)),
		0,
	)
	if requiredSize == 0 {
		return "", fmt.Errorf("SetupDiGetDeviceInterfaceDetailW: missing required buffer size")
	}

	buffer := make([]byte, requiredSize)
	detail := (*spDeviceInterfaceDetailData)(unsafe.Pointer(&buffer[0]))
	detail.Size = deviceInterfaceDetailDataSize()

	ret, _, err := procSetupDiGetDeviceInterfaceDetailW.Call(
		handle,
		uintptr(unsafe.Pointer(data)),
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(requiredSize),
		0,
		0,
	)
	if ret == 0 {
		return "", fmt.Errorf("SetupDiGetDeviceInterfaceDetailW: %w", err)
	}

	return utf16PtrToString(&detail.DevicePath), nil
}

func deviceInterfaceDetailDataSize() uint32 {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		return 8
	}
	return 6
}

func windowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDeviceChange:
		if globalWatcher == nil || lParam == 0 {
			return 0
		}
		header := (*devBroadcastHdr)(unsafe.Pointer(lParam))
		if header.DeviceType != dbtDevtypDeviceInterface {
			return 0
		}
		switch wParam {
		case dbtDeviceArrival:
			globalWatcher.refreshPresence("arrival event")
		case dbtDeviceRemoveComplete:
			globalWatcher.refreshPresence("remove event")
		}
		return 0
	case wmDestroy:
		if globalWatcher != nil {
			globalWatcher.onWindowDestroyed(hwnd)
		}
		procPostQuitMessage.Call(0)
		return 0
	default:
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
}

func getModuleHandle() (uintptr, error) {
	handle, _, err := procGetModuleHandleW.Call(0)
	if handle == 0 {
		return 0, err
	}
	return handle, nil
}

func utf16PtrToString(ptr *uint16) string {
	if ptr == nil {
		return ""
	}

	var chars []uint16
	for offset := uintptr(0); ; offset += 2 {
		ch := *(*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(ptr)) + offset))
		if ch == 0 {
			break
		}
		chars = append(chars, ch)
	}
	return syscall.UTF16ToString(chars)
}
