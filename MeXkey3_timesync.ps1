$targetVid = "303a"
$targetPid = "0030"

while ($true) {
    $usbDevices = Get-PnpDevice -Class USB | Where-Object Status -eq "OK"
    
    foreach ($device in $usbDevices) {
        if ($device.InstanceId -like "*VID_$targetVid&PID_$targetPid*") {
            Write-Host "Target USB device detected. Waiting 10 seconds..."
            Start-Sleep -Seconds 10 # 等待10秒发送同步命令

            $timestamp=[int]([System.DateTimeOffset]::UtcNow.ToUnixTimeSeconds()); 
            $msg=[System.Text.Encoding]::ASCII.GetBytes("timestamp=$timestamp"); 
            $udp=New-Object System.Net.Sockets.UdpClient; 
            $udp.Send($msg, $msg.Length, '172.16.8.1', 22);
            $udp.Close()

            Write-Host "UDP command executed successfully."
            exit
        }
    }
    Start-Sleep -Seconds 5 # 每5秒检测一次USB设备是否连接
}