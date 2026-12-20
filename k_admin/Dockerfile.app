# KAdmin（PezMax-Go 后端）应用镜像：内置 LibreOffice，支持 doc/docx/ppt/pptx → PDF 转档。
# 一般不直接构建，由根目录 docker-compose.yml 的 kadmin 服务（profiles: ["app"]）引用：
#   docker compose --profile app build kadmin
#   docker compose --profile app up -d kadmin

# ---------- 构建阶段 ----------
# 构建上下文必须是仓库根目录：k_admin/go.mod 通过 ../PezMax-Agent 引用了
# 相邻 Go module，context 只有 k_admin 时 `go mod download` 找不到它。
FROM golang:1.22-bookworm AS build
WORKDIR /src
COPY k_admin/go.mod k_admin/go.sum ./k_admin/
COPY PezMax-Agent/go.mod PezMax-Agent/go.sum ./PezMax-Agent/
WORKDIR /src/k_admin
RUN go mod download
WORKDIR /src
COPY k_admin ./k_admin
COPY PezMax-Agent ./PezMax-Agent
WORKDIR /src/k_admin
RUN CGO_ENABLED=0 go build -trimpath -o /out/k_admin .

# ---------- 运行阶段 ----------
# writer 负责 doc/docx，impress 负责 ppt/pptx；Noto CJK 保证中文文档转档不缺字。
FROM debian:bookworm-slim
ARG DEBIAN_MIRROR=
RUN if [ -n "$DEBIAN_MIRROR" ]; then \
        sed -i "s|http://deb.debian.org|${DEBIAN_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; \
    fi \
    && env -u HTTP_PROXY -u HTTPS_PROXY -u http_proxy -u https_proxy \
        apt-get -o Acquire::Retries=5 update \
    && env -u HTTP_PROXY -u HTTPS_PROXY -u http_proxy -u https_proxy \
        apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
        ca-certificates \
        libreoffice-writer \
        libreoffice-impress \
        fonts-dejavu-core \
        fonts-noto-cjk \
        tzdata \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY --from=build /out/k_admin ./k_admin

ENV TZ=Asia/Shanghai \
    KADMIN_APP_PORT=9033 \
    KADMIN_SOFFICE_BIN=soffice \
    KADMIN_CONVERT_TIMEOUT=2m \
    KADMIN_CONVERT_CONCURRENCY=2

EXPOSE 9033
# 上传/静态文件与 soffice 用户目录均需可写
VOLUME ["/app/uploads", "/tmp"]

ENTRYPOINT ["./k_admin"]
