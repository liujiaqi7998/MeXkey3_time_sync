# MeXkey3 Time Sync

`MeXkey3 Time Sync` 是一个运行在 Windows 上的常驻后台程序，用来监听指定 USB 设备的插入事件，并在设备插入后延迟 10 秒，通过 UDP 向目标地址发送当前 UTC 时间戳。

这个项目是根据 [MeXkey3_timesync.ps1](MeXkey3_timesync.ps1) 改写的 Go 版本，主要改进点是：

- 不再每 5 秒轮询 USB 设备
- 改为基于 Windows `WM_DEVICECHANGE` 的事件驱动监听
- 可以作为 Windows Service 常驻后台运行
- 每次设备重新插入后都会同步一次时间

## 快速开始使用

1. 下载发布包：
   `https://github.com/liujiaqi7998/MeXkey3_time_sync/releases/download/v0.1.0/MeXkey3_time_sync.zip`

2. 解压到一个非中文路径的目录。

3. 使用管理员权限运行 [service_manager.bat](service_manager.bat)。

4. 在菜单中依次选择：
   `1. 注册服务`
   `2. 启动服务`

如果需要卸载：

1. 在菜单中先选择 `3. 停止服务`

2. 再选择 `5. 删除服务`


## 当前行为

程序内置的目标参数如下：

- USB VID: `303A`
- USB PID: `0030`
- UDP 目标地址: `172.16.8.1:22`
- 发送内容: `timestamp=<UTC Unix 秒>`

同步规则：

- 程序启动时，如果设备已经插着，不会立刻同步
- 只有在设备发生一次“重新插入”后，才会触发同步
- 设备插入后等待 10 秒，再发送 UDP
- 如果这 10 秒内设备被拔出，则取消本次同步
- 后续每次重新插入，都会再同步一次

## 构建

在项目目录执行：

```powershell
go build ./...
```

生成独立可执行文件：

```powershell
go build -o .\MeXkey3TimeSync.exe .
```

当前已生成的文件路径：

- [MeXkey3TimeSync.exe](MeXkey3TimeSync.exe)

## 控制台运行

直接运行：

```powershell
.\MeXkey3TimeSync.exe
```

控制台模式下：

- 程序会持续运行并监听设备插拔
- 日志会同时输出到控制台和日志文件
- 按 `Ctrl+C` 可退出

## 作为 Windows 服务运行

先构建主程序：

```powershell
go build -o .\MeXkey3TimeSync.exe .
```

然后运行交互式脚本：

```bat
service_manager.bat
```

脚本会显示菜单，可以直接选择：

- 注册服务
- 启动服务
- 停止服务
- 重启服务
- 删除服务
- 查看服务状态

说明：

- 脚本默认管理当前目录下的 `MeXkey3TimeSync.exe`
- 涉及注册、启动、停止、删除服务时，需要用管理员权限运行脚本

## 日志

日志文件位置：

- [logs/MeXkey3TimeSync.log](logs/MeXkey3TimeSync.log)

日志内容包括：

- 服务启动和停止
- 目标设备插入和移除
- 已安排的延迟同步
- UDP 发送成功或失败

日志轮转规则：

- 当前日志目录为 `logs`
- 单个日志文件最大为 `10 MB`
- 超过上限后会自动轮转
- 历史日志最多保留 `5` 个备份文件，名称类似 `MeXkey3TimeSync.log.1`

## 代码入口

- 主程序入口：[main.go](main.go)
- 原始脚本：[MeXkey3_timesync.ps1](MeXkey3_timesync.ps1)

## 注意事项

- 当前代码只支持 Windows
- 如果以后需要支持多个设备、多个目标地址，或者把配置放到文件里，可以继续扩展

