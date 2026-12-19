import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const DEPLOY_DIR = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(DEPLOY_DIR, '..', '..')
const DOCKERFILE = readFileSync(resolve(DEPLOY_DIR, 'Dockerfile.agentd'), 'utf8')
const COMPOSE = readFileSync(resolve(DEPLOY_DIR, 'docker-compose.assistantd.yml'), 'utf8')
const ENV_EXAMPLE = readFileSync(resolve(DEPLOY_DIR, 'assistantd.env.example'), 'utf8')
const DOC = readFileSync(resolve(REPO_ROOT, 'PezMax-Agent', 'docs', 'assistantd-deployment.md'), 'utf8')

function nonCommentLines(text) {
    return text
        .split(/\r?\n/)
        .map(line => line.trim())
        .filter(line => line && !line.startsWith('#'))
        .join('\n')
}

function parseEnv(text) {
    const values = {}
    for (const rawLine of text.split(/\r?\n/)) {
        const line = rawLine.trim()
        if (!line || line.startsWith('#')) continue
        const index = line.indexOf('=')
        if (index <= 0) continue
        values[line.slice(0, index)] = line.slice(index + 1)
    }
    return values
}

test('Dockerfile.agentd pins build/runtime images and safely installs verified DSH from repo-root context', () => {
    assert.match(DOCKERFILE, /^FROM golang:1\.22-bookworm AS build$/m)
    assert.match(DOCKERFILE, /^FROM node:24-bookworm-slim AS runtime$/m)
    assert.match(DOCKERFILE, /build context is the repository root/i)
    assert.match(DOCKERFILE, /COPY PezMax-Agent \/src\/PezMax-Agent/)
    assert.match(DOCKERFILE, /COPY k_admin \/src\/k_admin/)
    assert.match(DOCKERFILE, /go build[\s\S]*\.\/cmd\/assistantd/)
    assert.match(DOCKERFILE, /@deepseek-ai\/dsh@0\.3\.0-rc\.4/)
    assert.match(DOCKERFILE, /npm install[\s\S]*--ignore-scripts[\s\S]*--userconfig=\/tmp\/npm-user\.npmrc[\s\S]*--globalconfig=\/tmp\/npm-global\.npmrc[\s\S]*@deepseek-ai\/dsh@0\.3\.0-rc\.4/)
    assert.match(DOCKERFILE, /HOME=\/tmp\/npm-home npm install/)
    assert.match(DOCKERFILE, /: > \/tmp\/npm-user\.npmrc/)
    assert.match(DOCKERFILE, /: > \/tmp\/npm-global\.npmrc/)
    const userConfig = /--userconfig=(\S+)/.exec(DOCKERFILE)?.[1]
    const globalConfig = /--globalconfig=(\S+)/.exec(DOCKERFILE)?.[1]
    assert.ok(userConfig && globalConfig)
    assert.notEqual(userConfig, globalConfig, 'npm user/global config files must be distinct')
    assert.match(
        DOCKERFILE,
        /p\.name !== '@deepseek-ai\/dsh' \|\| p\.version !== '0\.3\.0-rc\.4'/
    )
    assert.match(
        DOCKERFILE,
        /COPY --chown=node:node PezMax-Agent\/dsh \/opt\/assistantd\/bundle/
    )
    assert.match(DOCKERFILE, /ASSISTANT_BUNDLE_DIR=\/opt\/assistantd\/bundle/)
    assert.match(DOCKERFILE, /ASSISTANT_DSH_VERSION=0\.3\.0-rc\.4/)
    assert.match(DOCKERFILE, /ASSISTANT_ENABLED=false/)
    assert.match(DOCKERFILE, /USER node/)
    assert.match(DOCKERFILE, /EXPOSE 9034/)
    assert.match(DOCKERFILE, /HEALTHCHECK[\s\S]*\/readyz/)
    assert.match(DOCKERFILE, /ENTRYPOINT \["\/usr\/local\/bin\/assistantd"\]/)
    assert.equal(/\bKADMIN_/.test(nonCommentLines(DOCKERFILE)), false)
    assert.equal((DOCKERFILE.match(/npm\s+install\b/g) || []).length, 1)
    assert.equal(/(?:MASTER_KEY|PASSWORD|TOKEN|SECRET)\s*=\s*[0-9a-fA-F]{32,}/i.test(DOCKERFILE), false)
})

test('compose example is optional/default OFF with independent DB/volumes, expose-only 9034 and locked-down container', () => {
    const compose = nonCommentLines(COMPOSE)
    assert.match(compose, /profiles:\s*\["assistant"\]/)
    assert.match(compose, /ASSISTANT_ENABLED:\s*\$\{ASSISTANT_ENABLED:-false\}/)
    assert.match(compose, /ASSISTANT_ALLOW_LOOPBACK:\s*\$\{ASSISTANT_ALLOW_LOOPBACK:-false\}/)
    assert.match(compose, /expose:\s*\n\s*- "9034"/)
    assert.equal(/^\s*ports:/m.test(compose), false, 'compose must not publish 9034 to the host by default')
    assert.equal(/(?:127\.0\.0\.1|0\.0\.0\.0):9034:9034/.test(compose), false)
    assert.match(compose, /read_only:\s*true/)
    assert.match(compose, /\/tmp:rw,noexec,nosuid,size=64m,mode=1777/)
    assert.match(compose, /cap_drop:\s*\n\s*- ALL/)
    assert.match(compose, /no-new-privileges:true/)
    assert.match(compose, /user:\s*"node"/)
    assert.match(compose, /assistant-postgres:/)
    assert.match(compose, /POSTGRES_DB:\s*\$\{ASSISTANT_DB_NAME:-assistantd\}/)
    assert.match(compose, /POSTGRES_USER:\s*\$\{ASSISTANT_BOOTSTRAP_USER:-assistant_root\}/)
    assert.match(compose, /assistant_pgdata:\/var\/lib\/postgresql\/data/)
    assert.match(compose, /assistant_dsh_home:\/var\/lib\/assistantd\/dsh/)
    assert.match(compose, /context:\s*\$\{ASSISTANT_WORKSPACE_ROOT:-\.\.\/\.\.\}/)
    assert.match(compose, /dockerfile:\s*PezMax-Agent\/deploy\/Dockerfile\.agentd/)
    assert.match(compose, /ASSISTANT_PLATFORM_BASE_URL:\s*\$\{ASSISTANT_PLATFORM_BASE_URL:-https:\/\/platform\.example\.invalid\}/)
    assert.match(compose, /ASSISTANT_MODEL_MASTER_KEY:\s*\$\{ASSISTANT_MODEL_MASTER_KEY:-\}/)
    assert.equal(/\bKADMIN_/.test(compose), false, 'standalone service must use ASSISTANT_* variables')
    assert.equal(/PEZMAX_(?:DB|REDIS|MINIO)_/.test(compose), false, 'main business services are not shared')
    assert.equal(/postgres_data|minio_data|redis_data|kadmin_uploads/.test(compose), false)
    assert.equal(/auth\.json|\.dsh/.test(compose), false, 'no host DSH credential/profile bind is allowed')
    assert.equal(/(?:MASTER_KEY|PASSWORD|TOKEN|SECRET)\s*:\s*[0-9a-fA-F]{32,}/i.test(compose), false)
})

test('assistantd env example is placeholder-only, default OFF and uses clear ASSISTANT_* names', () => {
    const vars = parseEnv(ENV_EXAMPLE)
    const expected = [
        'ASSISTANT_ENABLED',
        'ASSISTANT_IMAGE_SHA',
        'ASSISTANT_LISTEN_ADDR',
        'ASSISTANT_ALLOW_LOOPBACK',
        'ASSISTANT_PLATFORM_BASE_URL',
        'ASSISTANT_DB_HOST',
        'ASSISTANT_DB_PORT',
        'ASSISTANT_DB_NAME',
        'ASSISTANT_DB_USER',
        'ASSISTANT_BOOTSTRAP_USER',
        'ASSISTANT_DB_ADMIN_PASSWORD',
        'ASSISTANT_DB_PASSWORD',
        'ASSISTANT_DB_SSLMODE',
        'ASSISTANT_MODEL_MASTER_KEY',
        'ASSISTANT_DSH_HOME',
        'ASSISTANT_BUNDLE_DIR',
        'ASSISTANT_DSH_PACKAGE',
        'ASSISTANT_DSH_VERSION',
        'ASSISTANT_NODE_BIN'
    ]
    for (const name of expected) assert.ok(name in vars, `${name} must be documented`)
    assert.equal(vars.ASSISTANT_ENABLED, 'false')
    assert.equal(vars.ASSISTANT_ALLOW_LOOPBACK, 'false')
    assert.equal(vars.ASSISTANT_DB_NAME, 'assistantd')
    assert.equal(vars.ASSISTANT_DB_USER, 'assistant_app')
    assert.equal(vars.ASSISTANT_BOOTSTRAP_USER, 'assistant_root')
    assert.equal(vars.ASSISTANT_DSH_VERSION, '0.3.0-rc.4')
    assert.equal(vars.ASSISTANT_DSH_HOME, '/var/lib/assistantd/dsh')
    assert.equal(vars.ASSISTANT_BUNDLE_DIR, '/opt/assistantd/bundle')
    assert.match(vars.ASSISTANT_IMAGE_SHA, /^<.+>$/)
    assert.match(vars.ASSISTANT_DB_PASSWORD, /^<.+>$/)
    assert.match(vars.ASSISTANT_MODEL_MASTER_KEY, /^<.+>$/)
    assert.equal(/[0-9a-fA-F]{32,}/.test(vars.ASSISTANT_MODEL_MASTER_KEY), false)
    assert.equal(/[0-9a-fA-F]{32,}/.test(vars.ASSISTANT_DB_PASSWORD), false)
    const platform = new URL(vars.ASSISTANT_PLATFORM_BASE_URL)
    assert.equal(platform.protocol, 'https:')
    assert.equal(platform.hostname.endsWith('.invalid'), true)

    for (const key of Object.keys(vars)) {
        assert.equal(/^KADMIN_|^PEZMAX_|^PESMAX_/.test(key), false, `unexpected backend variable ${key}`)
        if (/PASSWORD|MASTER_KEY|TOKEN|SECRET/i.test(key)) {
            assert.match(vars[key], /^(?:<.+>)?$/, `${key} must stay blank or placeholder-only`)
        }
    }
    assert.equal(/(?:sk-|ghp_|github_pat_|AKIA|xox[baprs]-)/.test(ENV_EXAMPLE), false)
    assert.equal(/(?:~\/\.dsh|auth\.json)/.test(ENV_EXAMPLE), false)
})

test('deployment doc records SSOT/adapter seam, zero-backend-change path, release gates and honest unimplemented boundaries', () => {
    assert.ok(DOC.trim().length > 1000)
    for (const expected of [
        '源码在同一 Git 仓库不等于同进程',
        '独立部署',
        '独立回滚',
        '最小鉴权/转发',
        'getInfo',
        'file/list',
        'ebook/list',
        'bookmark/list',
        '零后端改动对接',
        'SSOT',
        'GoAdmin',
        'adapter seam',
        'owner',
        'SQL Store',
        '独立 assistant PostgreSQL',
        '主机',
        '授权窗口',
        '镜像 SHA',
        'ready/health check',
        '备份',
        '回滚',
        '不连接、不部署任何真实生产环境',
        'docker build',
        '不是构建成功证据',
        'PezMax-Agent/cmd/assistantd',
        '尚未',
        'VITE_ASSISTANT_API_URL',
        '/datum/assistant',
        'turns',
        '202',
        'ASSISTANT_ENABLED=false',
        'ASSISTANT_MODEL_MASTER_KEY',
        '~/.dsh',
        'auth.json',
        'placeholder-only',
        'expose 9034',
        '只读根',
        'cap_drop'
    ]) {
        assert.ok(DOC.includes(expected), `deployment doc must document ${expected}`)
    }
    assert.equal(/[A-Z]:\\|C:\\Users|\/home\/|Saiku/i.test(DOC), false)
    assert.equal(/(?:MASTER_KEY|PASSWORD|TOKEN|SECRET)\s*[=:]\s*[0-9a-fA-F]{32,}/i.test(DOC), false)
})
