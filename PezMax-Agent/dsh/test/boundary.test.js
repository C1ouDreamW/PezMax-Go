import test from 'node:test';
import assert from 'node:assert/strict';
import {
  createSessionEventProjector,
  projectSessionEvent,
  projectSessionEvents,
  redactText,
} from '../src/projection.js';

test('projection never reads reasoning blocks, raw tool arguments, or tool-result bodies', () => {
  const forbiddenAccess = () => {
    throw new Error('private field was read by projection');
  };
  const assistant = {
    type: 'assistant/message',
    seq: 1,
    data: {
      message: {
        content: [
          {
            type: 'reasoning',
            get text() { forbiddenAccess(); },
          },
          {
            type: 'tool-call',
            id: 'call-private',
            name: 'retired_tool',
            get arguments() { forbiddenAccess(); },
          },
          { type: 'text', text: '只输出可见文本 Authorization: Bearer fake-boundary-bearer' },
        ],
        get reasoning() { forbiddenAccess(); },
      },
      get stream() { forbiddenAccess(); },
    },
  };
  const callData = { callId: 'call-private', name: 'search_resources' };
  Object.defineProperty(callData, 'arguments', { enumerable: true, get: forbiddenAccess });
  const toolCall = { type: 'tool/call', seq: 2, data: callData };
  const resultMessage = { toolCallId: 'call-private', isError: false };
  Object.defineProperty(resultMessage, 'content', { enumerable: true, get: forbiddenAccess });
  const resultData = { message: resultMessage };
  Object.defineProperty(resultData, 'error', { enumerable: true, get: forbiddenAccess });
  const toolResult = { type: 'tool/result', seq: 3, data: resultData };

  const projected = projectSessionEvents([assistant, toolCall, toolResult], {
    secrets: ['fixture-boundary-secret'],
  });
  assert.deepEqual(projected.map(item => [item.type, item.stage ?? item.role]), [
    ['message', 'assistant'],
    ['progress', 'search'],
    ['progress', 'organize'],
  ]);
  const serialized = JSON.stringify(projected);
  for (const forbidden of [
    'fake-boundary-bearer',
    'reasoning',
    'arguments',
    'tool-call',
  ]) {
    assert.equal(serialized.includes(forbidden), false, `projection leaked ${forbidden}`);
  }
  assert.equal(
    redactText('Authorization: Bearer fake-boundary-bearer', ['fixture-boundary-secret'])
      .includes('fake-boundary-bearer'),
    false,
  );
});

test('projection boundary ignores unknown tools/unpaired results and redacts configured values on every path', () => {
  const secret = 'fixture-boundary-secret-UNIQUE-7788';
  const projector = createSessionEventProjector();
  projector.addSecret(secret);

  assert.deepEqual(projector.project({
    type: 'tool/call', seq: 1, data: { callId: `call-${secret}`, name: 'retired_tool', arguments: `{"x":"${secret}"}` },
  }), []);
  assert.deepEqual(projector.project({
    type: 'tool/result', seq: 2,
    data: { message: { toolCallId: `call-${secret}`, isError: false, content: [{ type: 'text', text: secret }] } },
  }), []);
  const searchCall = projector.project({
    type: 'tool/call', seq: 3, data: { callId: secret, name: 'search_resources', arguments: secret },
  });
  assert.equal(searchCall.length, 1);
  assert.equal(JSON.stringify(searchCall).includes(secret), false);
  const firstResult = projector.project({
    type: 'tool/result', seq: 4,
    data: { message: { toolCallId: secret, isError: false, content: [{ type: 'text', text: secret }] } },
  });
  assert.equal(firstResult[0].stage, 'organize');
  const duplicateResult = projector.project({
    type: 'tool/result', seq: 5,
    data: { message: { toolCallId: secret, isError: false, content: [{ type: 'text', text: secret }] } },
  });
  assert.deepEqual(duplicateResult, [], 'duplicate result after correlation cleared must stay private');
  assert.deepEqual(projectSessionEvent({
    type: 'user/message', seq: 6,
    data: { source: { kind: 'pezmax-study-profile' }, content: [{ type: 'text', text: secret }] },
  }, { secrets: [secret] }), []);
});
