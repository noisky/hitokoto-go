# syntax=docker/dockerfile:1

# 极简 Go 静态二进制运行环境镜像（不包含编译工具与源码）
# 使用方式：本机交叉编译 Linux 静态产物后，通过 docker-compose 挂载 ./bin/hitokoto-go 到 /app/server 运行
FROM alpine:3.21

WORKDIR /app

# 切换 Alpine 软件源为阿里云国内镜像，安装证书、时区与 su-exec 降权工具，并创建非 root 运行用户
RUN sed -i 's/dl-cdn.alpinelinux.org/mirrors.aliyun.com/g' /etc/apk/repositories && \
    apk add --no-cache ca-certificates tzdata su-exec && \
    ln -snf /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && \
    echo "Asia/Shanghai" > /etc/timezone && \
    addgroup -S app && adduser -S app -G app && \
    mkdir -p /app/data /app/logs && \
    chown -R app:app /app

# 生成启动脚本：自动授予挂载二进制可执行权限与缓存目录写权限，随后降权为 app 用户并以 exec 保持 PID 1 接收 SIGTERM
RUN printf '#!/bin/sh\nset -e\nchmod 755 /app/server\nmkdir -p /app/data /app/logs\nchown -R app:app /app/data /app/logs\n[ -f /app/config.yaml ] && chmod a+r /app/config.yaml || true\nexec su-exec app /app/server "$@"\n' > /usr/local/bin/entrypoint.sh && \
    chmod 755 /usr/local/bin/entrypoint.sh

# 默认使用上海时区
ENV TZ=Asia/Shanghai

# 声明服务监听端口
EXPOSE 8080

# 通过入口脚本自动授权并降权启动服务
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
