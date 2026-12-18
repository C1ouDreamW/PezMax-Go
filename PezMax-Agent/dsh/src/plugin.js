/**
 * DSH Cordis plugin for the PezMax study preset.
 *
 * The preset mounts this plugin in its scoped setup context. It reads the
 * host's explicit JSON config from an environment variable and, for each Agent
 * composed under this preset, registers the single read-only search_resources
 * tool in that Agent's own scope and masks every inherited tool with an empty
 * allow restriction there (the same scope's own registration stays visible and
 * callable). A bounded host-configured study-profile reminder is injected
 * before real user prompts as background context, explicitly not a new user
 * instruction.
 *
 * Why per-agent registration instead of a preset-scope restriction: a
 * preset-scope restriction also masks the preset scope's own registrations
 * from descendant Agent lookups, which made the model see search_resources
 * while execution rejected it as unknown. Registering and restricting in
 * agent.ctx keeps our tool in the exempt own layer.
 */

import { randomUUID } from 'node:crypto';
import { loadHostConfig, renderStudyProfileReminder } from './config.js';
import { createSearchResourcesTool } from './catalog.js';

export const name = 'pezmax-study';
export const inject = ['tools', 'agents'];

function createStudyProfileMessage(reminderText) {
  return {
    id: randomUUID(),
    role: 'user',
    content: [{ type: 'text', text: reminderText }],
    source: {
      kind: 'pezmax-study-profile',
      form: 'snapshot',
      sections: [{ name: 'pezmax-study-profile', text: reminderText }],
    },
  };
}

export function apply(ctx, config = {}) {
  const configEnv = config?.configEnv ?? 'PEZMAX_DSH_CONFIG';
  const hostConfig = loadHostConfig(process.env, configEnv);

  const searchTool = createSearchResourcesTool(hostConfig);
  // agent/created is awaited before queued work is released, so the scoped
  // registration and restriction exist before the first ToolStep capture.
  ctx.on('agent/created', ({ agent }) => {
    const agentTools = agent?.ctx?.tools;
    if (typeof agentTools?.restrict !== 'function' || typeof agentTools?.register !== 'function') {
      throw new Error('PezMax study requires agent.ctx.tools.restrict/register for the read-only tool whitelist');
    }
    agentTools.restrict({ allow: [] });
    agentTools.register(searchTool);
  });

  const reminderText = renderStudyProfileReminder(
    hostConfig.studyProfile.text,
    hostConfig.studyProfile.maxChars,
  );

  ctx.on('agent/pre-step', async ({ signal }, next) => {
    const decision = await next();
    if (decision?.kind === 'reject' || signal?.aborted) return decision;
    if (!Array.isArray(decision?.messages)) return decision;
    // Only attach to steps admitting a real human prompt, not every tool step.
    if (!decision.messages.some(message => message?.source?.kind === 'user')) return decision;
    if (decision.messages.some(message => message?.source?.kind === 'pezmax-study-profile')) return decision;
    return {
      ...decision,
      messages: [...decision.messages, createStudyProfileMessage(reminderText)],
    };
  }, { prepend: true });
}
