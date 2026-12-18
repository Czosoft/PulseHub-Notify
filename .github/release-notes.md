在 [PulseHub v1.4.0](https://github.com/Czosoft/PulseHub/releases/tag/v1.4.0) 的「插件 → 通知中心」中配置 PushPlus 微信推送。可独立安装，无需安装 Clock。

- 同一台设备可以加入多个通知组，各组分别配置接收人、规则和通知间隔。同一次变化命中多个组时，同一目标只发一次。
- 支持个人、Topic 群组和手动自定义通知。可查询受理结果、筛选记录、调整保留天数或关闭日志。
- 新推送记录按北京时间显示到毫秒，原有记录保留秒级精度。升级时重新构建镜像，并校验运行容器中的程序。

下载 **PulseHub-Notify.zip** 和 **SHA256SUMS**，放到 Hub-Docker 目录后执行以下命令。升级会保留 `plugins/notify/data/` 中的配置和记录。

~~~sh
sha256sum -c SHA256SUMS &&
sudo unzip -o PulseHub-Notify.zip &&
sudo sh plugins/notify/notify.sh up
~~~

确认出现「Notify 运行程序校验通过」，刷新浏览器后按[配置说明](https://github.com/Czosoft/PulseHub-Notify/blob/v0.6.2/README.md#开启微信推送)添加接收人。支持 Linux amd64 和 arm64。
