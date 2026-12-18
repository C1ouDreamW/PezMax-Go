import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import {
  CATALOG_LIMITS,
} from '../src/config.js';
import {
  READ_ONLY_TOOL_WHITELIST,
  SEARCH_TOOL_OUTPUT_SCHEMA,
  SEARCH_TOOL_PARAMETERS,
  createSearchResourcesTool,
  parseCatalogJson,
  searchResources,
  validateSearchArguments,
} from '../src/catalog.js';

async function withServer(handler, run) {
  const server = createServer(handler);
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const port = server.address().port;
  try {
    return await run(`http://127.0.0.1:${port}`);
  } finally {
    server.closeAllConnections?.();
    await new Promise(resolve => server.close(resolve));
  }
}

function jsonResponse(response, body, status = 200) {
  const payload = JSON.stringify(body);
  response.writeHead(status, {
    'content-type': 'application/json; charset=utf-8',
    'content-length': Buffer.byteLength(payload),
  });
  response.end(payload);
}

function rawResponse(response, status, body) {
  response.writeHead(status, { 'content-type': 'text/plain; charset=utf-8' });
  response.end(body);
}

const catalogBase = (origin) => ({
  catalog: { baseUrl: `${origin}/api`, tokenEnv: 'TEST_CATALOG_TOKEN' },
});

test('read-only tool whitelist, schema subset, and argument bounds fail closed', () => {
  assert.deepEqual(READ_ONLY_TOOL_WHITELIST, ['search_resources']);
  assert.equal(SEARCH_TOOL_PARAMETERS.type, 'object');
  assert.equal(SEARCH_TOOL_PARAMETERS.additionalProperties, false);
  assert.deepEqual(SEARCH_TOOL_PARAMETERS.required, ['kinds', 'keyword']);
  assert.deepEqual(Object.keys(SEARCH_TOOL_PARAMETERS.parameters ?? {}), []);
  assert.deepEqual(
    Object.keys(SEARCH_TOOL_PARAMETERS.properties).sort(),
    ['fileType', 'kinds', 'keyword', 'school', 'subject', 'yearFrom', 'yearTo'].sort(),
  );
  // The enforced DSH schema subset rejects extra keywords such as minimum/maxLength.
  const allowedSchemaKeys = new Set([
    'type', 'oneOf', 'properties', 'required', 'additionalProperties',
    'items', 'enum', 'const', 'description', 'title', 'default', 'examples',
  ]);
  const walk = (node) => {
    if (!node || typeof node !== 'object') return;
    for (const [key, value] of Object.entries(node)) {
      assert.ok(allowedSchemaKeys.has(key), `unsupported schema key ${key}`);
      if (key === 'properties') {
        for (const propertySchema of Object.values(value)) walk(propertySchema);
      } else if (key === 'items') {
        walk(value);
      } else if (key === 'oneOf') {
        for (const branch of value) walk(branch);
      }
    }
  };
  walk(SEARCH_TOOL_PARAMETERS);
  walk(SEARCH_TOOL_OUTPUT_SCHEMA);
  walk(SEARCH_TOOL_PARAMETERS);
  walk(SEARCH_TOOL_OUTPUT_SCHEMA);

  const valid = validateSearchArguments({
    kinds: ['file', 'file', 'bookmark'],
    keyword: '  数学  ',
    subject: '高等数学',
    school: '示例大学',
    yearFrom: 2020,
    yearTo: 2024,
    fileType: 1,
  });
  assert.deepEqual(valid.kinds, ['file', 'bookmark']);
  assert.equal(valid.keyword, '数学');
  assert.equal(valid.subject, '高等数学');

  const subjectOnly = validateSearchArguments({ kinds: ['ebook'], keyword: '', subject: '线性代数' });
  assert.equal(subjectOnly.subject, '线性代数');

  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', host: 'evil' }), /不支持的筛选条件/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', url: 'http://evil' }), /不支持的筛选条件/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', method: 'POST' }), /不支持的筛选条件/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', userId: '7' }), /不支持的筛选条件/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', status: 1 }), /不支持的筛选条件/);
  assert.throws(() => validateSearchArguments({ kinds: ['video'], keyword: '数学' }), /资源类型无效/);
  assert.throws(() => validateSearchArguments({ kinds: [], keyword: '数学' }), /资源类型无效/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '字'.repeat(101) }), /过长/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', yearFrom: 1899 }), /1900/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', yearTo: 2101 }), /1900/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', yearFrom: 2025, yearTo: 2020 }), /晚于/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', fileType: 7 }), /资料类型无效/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '数学', yearFrom: '2020' }), /整数/);
  assert.throws(() => validateSearchArguments({ kinds: ['file'], keyword: '', subject: '', school: '' }), /至少提供/);
});

test('long integer catalog IDs survive parsing as exact strings', () => {
  const parsed = parseCatalogJson('{"data":{"rows":[{"fileId":9223372036854775807}],"total":1},"code":200}');
  assert.equal(parsed.data.rows[0].fileId, '9223372036854775807');
  assert.equal(typeof parsed.data.rows[0].fileId, 'string');
  const safe = parseCatalogJson('{"id":9007199254740991,"ratio":1.25e2}');
  assert.equal(safe.id, 9007199254740991);
  assert.equal(safe.ratio, 125);
});

test('fixed GET endpoints, filtering, pagination stop, and secret-free metadata output', async () => {
  const requests = [];
  const rowsByKind = {
    file: [
      {
        fileId: '9223372036854775807', fileStatus: 1, fileName: '高等数学习题精选',
        fileUrl: '/files/private-storage/math.pdf', fileSubject: '高等数学',
        fileSchool: '示例大学', fileYear: 2023, fileType: 1, fileFormat: 'pdf',
        userId: 42, fileInfo: { path: 'C:/local/private/math.pdf' },
      },
      {
        fileId: '100', fileStatus: 0, fileName: '未审核资料',
        fileUrl: '/files/private-storage/unapproved.pdf', fileSubject: '高等数学',
        fileSchool: '示例大学', fileYear: 2023, fileType: 1,
      },
      {
        fileId: '101', fileStatus: 1, fileName: '旧年份资料',
        fileUrl: '/files/private-storage/old.pdf', fileSubject: '高等数学',
        fileSchool: '示例大学', fileYear: 2020, fileType: 1,
      },
      {
        fileId: '102', fileStatus: 1, fileName: '错误学科',
        fileUrl: '/files/private-storage/other.pdf', fileSubject: '线性代数',
        fileSchool: '示例大学', fileYear: 2023, fileType: 1,
      },
      {
        fileId: '104', fileStatus: 1, fileName: '坏链接',
        fileUrl: 'javascript:alert(1)', fileSubject: '高等数学',
        fileSchool: '示例大学', fileYear: 2023, fileType: 1,
      },
      {
        fileId: '105', fileStatus: 1, fileName: '本地路径',
        fileUrl: 'storage/private.pdf', fileSubject: '高等数学',
        fileSchool: '示例大学', fileYear: 2023, fileType: 1,
      },
    ],
    bookmark: [
      {
        id: '200', status: 1, title: '数学复习书签', subject: '高等数学',
        url: 'https://bookmark.example/private/path', description: '书签说明文字',
        coverImage: 'https://cdn.example/private-cover.png', collection: '收藏夹',
        userId: 7,
      },
      {
        id: '201', status: 1, title: '坏书签', subject: '高等数学',
        url: 'javascript:alert(1)', description: '不应出现',
      },
    ],
  };
  await withServer((request, response) => {
    requests.push({
      method: request.method,
      url: request.url,
      headers: { ...request.headers },
    });
    const url = new URL(request.url, 'http://127.0.0.1');
    const kind = url.pathname.match(/^\/api\/datum\/(file|ebook|bookmark)\/list$/)?.[1];
    if (!kind) return rawResponse(response, 404, 'NOT_FOUND_BODY_SECRET');
    jsonResponse(response, {
      code: 200,
      data: { rows: rowsByKind[kind], total: rowsByKind[kind].length },
    });
  }, async (origin) => {
    const fakeToken = 'fake-platform-token-UNIQUE-9f3a';
    const fakeModelKey = 'fake-model-key-UNIQUE-7c2b';
    const config = catalogBase(origin);
    const env = { TEST_CATALOG_TOKEN: fakeToken, PEZMAX_MODEL_KEY: fakeModelKey };
    const args = {
      kinds: ['file', 'bookmark'],
      keyword: '数学',
      subject: '高等数学',
      school: '示例大学',
      yearFrom: 2022,
      yearTo: 2024,
      fileType: 1,
    };
    // Non-file kinds skip file-only filters honestly; exercise file filters alone first.
    const filteredFile = await searchResources({ ...args, kinds: ['file'] }, { config, env });
    assert.equal(requests.length, 1);
    assert.equal(filteredFile.modelResult.resources.length, 1);
    const file = filteredFile.modelResult.resources[0];
    assert.equal(file.kind, 'file');
    assert.equal(file.id, 'file-9223372036854775807');
    assert.equal(typeof file.id, 'string');
    assert.equal(file.title, '高等数学习题精选');
    assert.equal(file.school, '示例大学');
    assert.equal(file.year, 2023);
    assert.equal(file.fileType, 1);
    assert.equal(file.format, 'pdf');
    assert.ok(!filteredFile.modelResult.resources.some((item) =>
      item.title === '未审核资料' || item.title === '坏链接' || item.title === '本地路径' || item.title === '旧年份资料'));
    assert.deepEqual(filteredFile.modelResult.reports[0], {
      kind: 'file',
      scanned: 6,
      catalogTotal: 6,
      matchedInScanned: 1,
      shown: 1,
      partial: false,
      omittedInvalidRows: 3,
    });

    const result = await searchResources(
      { kinds: ['bookmark'], keyword: '数学', subject: '高等数学' },
      { config, env },
    );

    assert.equal(requests.length, 2);
    for (const request of requests) {
      assert.equal(request.method, 'GET');
      assert.equal(request.headers.authorization, `Bearer ${fakeToken}`);
      assert.equal(request.headers.referer, undefined);
      assert.equal(request.headers['x-referer'], undefined);
    }
    const fileUrl = new URL(requests[0].url, 'http://127.0.0.1');
    assert.equal(fileUrl.pathname, '/api/datum/file/list');
    assert.equal(fileUrl.searchParams.get('keyword'), '数学');
    assert.equal(fileUrl.searchParams.get('pageSize'), String(CATALOG_LIMITS.pageSize));
    assert.equal(fileUrl.searchParams.get('pageNum'), '1');
    assert.equal(fileUrl.searchParams.get('fileSubject'), '高等数学');
    assert.equal(fileUrl.searchParams.get('fileSchool'), '示例大学');
    assert.equal(fileUrl.searchParams.get('yearFrom'), '2022');
    assert.equal(fileUrl.searchParams.get('yearTo'), '2024');
    assert.equal(fileUrl.searchParams.get('fileType'), '1');
    for (const forbidden of ['userId', 'status', 'url', 'method', 'host', 'token']) {
      assert.equal(fileUrl.searchParams.has(forbidden), false, `query leaked ${forbidden}`);
    }
    const bookmarkUrl = new URL(requests[1].url, 'http://127.0.0.1');
    assert.equal(bookmarkUrl.pathname, '/api/datum/bookmark/list');
    assert.equal(bookmarkUrl.searchParams.get('keyword'), '数学');
    assert.equal(bookmarkUrl.searchParams.get('pageSize'), String(CATALOG_LIMITS.pageSize));
    assert.equal(bookmarkUrl.searchParams.get('pageNum'), '1');
    assert.equal(bookmarkUrl.searchParams.get('subject'), '高等数学');
    assert.equal(bookmarkUrl.searchParams.has('fileSubject'), false);
    assert.equal(bookmarkUrl.searchParams.has('userId'), false);
    assert.equal(bookmarkUrl.searchParams.has('status'), false);

    assert.equal(result.resources.length, 1);
    const bookmark = result.modelResult.resources[0];
    assert.equal(bookmark.kind, 'bookmark');
    assert.equal(bookmark.id, 'bookmark-200');
    assert.equal(bookmark.title, '数学复习书签');
    assert.equal(bookmark.description, '书签说明文字');
    assert.equal(bookmark.collection, '收藏夹');
    assert.ok(!result.modelResult.resources.some((item) => item.title === '坏书签'));
    assert.deepEqual(result.modelResult.reports[0], {
      kind: 'bookmark',
      scanned: 2,
      catalogTotal: 2,
      matchedInScanned: 1,
      shown: 1,
      partial: false,
      omittedInvalidRows: 1,
    });

    const tool = createSearchResourcesTool(config, { env });
    assert.equal(tool.name, 'search_resources');
    const rendered = [
      tool.output.render(args, filteredFile.modelResult)[0].text,
      tool.output.render(args, result.modelResult)[0].text,
    ].join('\n');
    for (const forbidden of [
      fakeToken, fakeModelKey, 'Bearer', 'fileUrl', 'fileInfo', 'userId', 'node',
      'private-storage', 'C:/local/private', 'https://bookmark.example',
      'https://cdn.example', 'coverImage', '/files/', 'storage/private.pdf',
      'https://',
    ]) {
      assert.equal(rendered.includes(forbidden), false, `model output leaked ${forbidden}`);
    }
    assert.ok(rendered.includes('高等数学习题精选'));
    assert.ok(rendered.includes('数学复习书签'));
    assert.equal(tool.output.render(args, result.modelResult)[0].type, 'text');
  });
});

test('per-kind 3-page / 150-scan / 5-show budget is enforced', async () => {
  const seenPages = [];
  await withServer((request, response) => {
    const url = new URL(request.url, 'http://127.0.0.1');
    const page = Number(url.searchParams.get('pageNum'));
    seenPages.push(page);
    const rows = Array.from({ length: 50 }, (_, index) => ({
      fileId: String(page * 1000 + index + 1),
      fileStatus: 1,
      fileName: `资料 ${page}-${index}`,
      fileUrl: '/files/ok.pdf',
      fileSubject: '高等数学',
      fileSchool: '示例大学',
      fileYear: 2023,
      fileType: 1,
    }));
    jsonResponse(response, { code: 0, data: { rows, total: 500 } });
  }, async (origin) => {
    const result = await searchResources(
      { kinds: ['file'], keyword: '数学', subject: '高等数学', school: '示例大学', yearFrom: 2020, yearTo: 2025 },
      { config: catalogBase(origin), env: { TEST_CATALOG_TOKEN: 'fake-token' } },
    );
    assert.deepEqual(seenPages, [1, 2, 3]);
    assert.equal(result.modelResult.resources.length, 5);
    assert.deepEqual(result.modelResult.reports, [{
      kind: 'file',
      scanned: 150,
      catalogTotal: 500,
      matchedInScanned: 150,
      shown: 5,
      partial: true,
      omittedInvalidRows: 0,
    }]);
  });
});

test('page failure keeps partial results and never leaks upstream body or token', async () => {
  let calls = 0;
  await withServer((request, response) => {
    calls += 1;
    const url = new URL(request.url, 'http://127.0.0.1');
    const page = Number(url.searchParams.get('pageNum'));
    if (page === 1) {
      jsonResponse(response, {
        code: 200,
        data: {
          rows: [{
            fileId: '301', fileStatus: 1, fileName: '第一页有效资料',
            fileUrl: '/files/ok.pdf', fileSubject: '数学',
            fileSchool: '示例大学', fileYear: 2023, fileType: 1,
          }],
          total: 100,
        },
      });
    } else {
      rawResponse(response, 500, 'UPSTREAM_BODY_SECRET_TOKEN=platform-secret-body');
    }
  }, async (origin) => {
    const result = await searchResources(
      { kinds: ['file'], keyword: '数学', subject: '数学' },
      {
        config: catalogBase(origin),
        env: { TEST_CATALOG_TOKEN: 'fake-token-partial-secret' },
      },
    );
    assert.equal(calls, 2);
    assert.equal(result.modelResult.resources.length, 1);
    assert.equal(result.modelResult.resources[0].id, 'file-301');
    assert.equal(result.modelResult.reports[0].failed, true);
    assert.equal(result.modelResult.reports[0].partial, true);
    assert.equal(result.modelResult.reports[0].shown, 1);
    const serialized = JSON.stringify(result);
    for (const forbidden of ['UPSTREAM_BODY_SECRET', 'platform-secret-body', 'fake-token-partial-secret', 'Bearer']) {
      assert.equal(serialized.includes(forbidden), false, `partial failure leaked ${forbidden}`);
    }
  });
});

test('first-page failure reports generic failed report without upstream body', async () => {
  await withServer((_request, response) => {
    rawResponse(response, 503, 'FIRST_PAGE_BODY_SECRET unauthorized details');
  }, async (origin) => {
    const result = await searchResources(
      { kinds: ['file'], keyword: '数学' },
      { config: catalogBase(origin), env: { TEST_CATALOG_TOKEN: 'fake-token-first-page' } },
    );
    assert.equal(result.modelResult.resources.length, 0);
    assert.equal(result.modelResult.reports[0].failed, true);
    assert.equal(result.modelResult.reports[0].shown, 0);
    const serialized = JSON.stringify(result);
    assert.equal(serialized.includes('FIRST_PAGE_BODY_SECRET'), false);
    assert.equal(serialized.includes('fake-token-first-page'), false);
    assert.ok(result.modelResult.reports[0].note.includes('不能据此判断没有匹配资源'));
  });
});

test('401 auth failure is fatal and error message excludes response body and token', async () => {
  await withServer((_request, response) => {
    rawResponse(response, 401, 'AUTH_BODY_SECRET expires=1 platform-secret-auth');
  }, async (origin) => {
    await assert.rejects(
      searchResources(
        { kinds: ['file'], keyword: '数学' },
        { config: catalogBase(origin), env: { TEST_CATALOG_TOKEN: 'fake-token-auth-secret' } },
      ),
      (error) => {
        assert.equal(error.code, 'catalog_auth_expired');
        assert.equal(error.message.includes('AUTH_BODY_SECRET'), false);
        assert.equal(error.message.includes('platform-secret-auth'), false);
        assert.equal(error.message.includes('fake-token-auth-secret'), false);
        return true;
      },
    );
  });
});

test('ebook/bookmark use subject only and skip unsupported file filters honestly', async () => {
  const requests = [];
  await withServer((request, response) => {
    requests.push(new URL(request.url, 'http://127.0.0.1'));
    jsonResponse(response, {
      code: 200,
      data: {
        rows: [{
          ebookId: '9223372036854775807', ebookStatus: 1, ebookName: '线性代数电子书',
          ebookUrl: 'https://files.example/private/book.pdf', ebookSubject: '线性代数',
          author: '作者', publisher: '出版社', ebookFormat: 'pdf', userId: 9,
        }],
        total: 1,
      },
    });
  }, async (origin) => {
    const config = catalogBase(origin);
    const env = { TEST_CATALOG_TOKEN: 'fake-token-ebook' };
    const ebookResult = await searchResources(
      { kinds: ['ebook'], keyword: '代数', subject: '线性代数' },
      { config, env },
    );
    assert.equal(requests.length, 1);
    assert.equal(requests[0].pathname, '/api/datum/ebook/list');
    assert.equal(requests[0].searchParams.get('subject'), '线性代数');
    assert.equal(requests[0].searchParams.has('fileSubject'), false);
    assert.equal(ebookResult.modelResult.resources.length, 1);
    assert.equal(ebookResult.modelResult.resources[0].id, 'ebook-9223372036854775807');
    assert.equal(ebookResult.modelResult.resources[0].author, '作者');
    const rendered = JSON.stringify(ebookResult.modelResult);
    assert.equal(rendered.includes('https://files.example'), false);
    assert.equal(rendered.includes('userId'), false);

    const skipped = await searchResources(
      { kinds: ['ebook', 'bookmark'], keyword: '代数', subject: '线性代数', school: '示例大学' },
      { config, env },
    );
    assert.equal(requests.length, 1, 'skipped kinds must not issue requests');
    assert.deepEqual(skipped.modelResult.resources, []);
    assert.equal(skipped.modelResult.reports.length, 2);
    for (const report of skipped.modelResult.reports) {
      assert.equal(report.skipped, true);
      assert.ok(report.note.includes('本次未查询'));
    }
  });
});

test('token is resolved from env reference only and missing token fails cleanly', async () => {
  const config = {
    catalog: { baseUrl: 'http://127.0.0.1:9/api', tokenEnv: 'MISSING_CATALOG_TOKEN' },
  };
  await assert.rejects(
    searchResources(
      { kinds: ['file'], keyword: '数学' },
      { config, env: {} },
    ),
    (error) => {
      assert.ok(error.message.includes('令牌不可用'));
      assert.equal(error.message.includes('MISSING_CATALOG_TOKEN'), false);
      return true;
    },
  );
  const token = await withServer((request, response) => {
    jsonResponse(response, { code: 200, data: { rows: [], total: 0 } });
  }, async (origin) => {
    const result = await searchResources(
      { kinds: ['file'], keyword: '数学' },
      { config: catalogBase(origin), env: { TEST_CATALOG_TOKEN: 'env-ref-token-xyz' } },
    );
    assert.equal(JSON.stringify(result).includes('env-ref-token-xyz'), false);
    return 'ok';
  });
  assert.equal(token, 'ok');
});
