/**
 * DSH Cordis plugin for the PezMax study preset.
 *
 * The preset mounts this plugin in its scoped setup context. It reads the
 * host's explicit JSON config from an environment variable and, for each Agent
 * composed under this preset, registers the read-only search_resources tool
 * in that Agent's own scope and masks every inherited tool with an empty allow
 * restriction there (the same scope's own registration/inclusion stays visible
 * and callable). Only an explicit user /subject-manager claim makes the
 * Agent-scoped subject tool visible; the real DSH Skill injection grants it
 * for that turn. A bounded host-configured study-profile reminder is injected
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
import {
  SUBJECT_MANAGER_SKILL,
  MANAGE_SUBJECTS_TOOL_NAME,
  createManageSubjectsTool,
} from './subjects.js';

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
  // DSH captures a step's tool definitions before the model request. A tool
  // registered or withdrawn after that capture may still be named in the
  // request yet fail later as UNKNOWN_TOOL. The documented provider pattern is
  // an Agent-scoped registry whose set(agent, names) controls visibility before
  // each step. This registry is included once in every Agent's own scope, so
  // the preset's inherited-tool restriction cannot mask it. It exposes nothing
  // until the actual skill-invocation message appears in that step.
  const visibleSubjectAgents = new WeakSet();
  const allowedSubjectAgents = new WeakSet();
  const manageSubjectsTool = createManageSubjectsTool(hostConfig, {
    isAuthorized: agent => Boolean(agent && allowedSubjectAgents.has(agent)),
  });
  const subjectToolRegistry = {
    get(name, scope) {
      if (name !== MANAGE_SUBJECTS_TOOL_NAME) return undefined;
      if (scope === undefined || visibleSubjectAgents.has(scope)) return manageSubjectsTool;
      return undefined;
    },
    getAll(scope) {
      if (scope === undefined || visibleSubjectAgents.has(scope)) return [manageSubjectsTool];
      return [];
    },
    set(agent, names) {
      if (names.includes(MANAGE_SUBJECTS_TOOL_NAME)) visibleSubjectAgents.add(agent);
      else visibleSubjectAgents.delete(agent);
    },
  };

  function isSubjectManagerInvocation(messages) {
    return messages.some(message => message?.source?.kind === 'skill-invocation'
      && message.source.name === SUBJECT_MANAGER_SKILL);
  }

  // Same whitespace-bounded grammar DSH's own Skill invocation uses. Only the
  // literal direct user message can set visibility; no plugin/tool/context
  // message can forge this gesture.
  const SUBJECT_GESTURE = /(^|\s)\/subject-manager(?=\s|$)/g;
  function isExplicitSubjectManagerPrompt(message) {
    if (message?.source?.kind !== 'user' || !Array.isArray(message.content)) return false;
    return message.content.some(block => block?.type === 'text'
      && typeof block.text === 'string' && [...block.text.matchAll(SUBJECT_GESTURE)].length > 0);
  }

  // agent/created is awaited before queued work is released, so the scoped
  // registration and restriction exist before the first ToolStep capture.
  ctx.on('agent/created', ({ agent }) => {
    const agentTools = agent?.ctx?.tools;
    if (typeof agentTools?.restrict !== 'function' || typeof agentTools?.register !== 'function') {
      throw new Error('PezMax study requires agent.ctx.tools.restrict/register for the read-only tool whitelist');
    }
    agentTools.restrict({ allow: [] });
    agentTools.register(searchTool);
    if (typeof agentTools.include !== 'function') {
      throw new Error('PezMax study requires agent.ctx.tools.include for the user-only subject Skill tool');
    }
    agentTools.include(subjectToolRegistry);
  });

  // Visibility must change before AgentLoop captures a step's tool definitions.
  // `agent/inbox/claimed` fires when the real user message is admitted, before
  // the step starts. The pre-step invocation remains the execution grant.
  ctx.on('agent/inbox/claimed', ({ agent, message }) => {
    if (!agent || message?.source?.kind !== 'user') return;
    if (isExplicitSubjectManagerPrompt(message)) {
      // Claim makes only the declaration visible. Execution remains denied
      // until pre-step sees the real DSH Skill-invocation injection.
      allowedSubjectAgents.delete(agent);
      subjectToolRegistry.set(agent, [MANAGE_SUBJECTS_TOOL_NAME]);
    }
    else {
      allowedSubjectAgents.delete(agent);
      subjectToolRegistry.set(agent, []);
    }
  });

  const reminderText = renderStudyProfileReminder(
    hostConfig.studyProfile.text,
    hostConfig.studyProfile.maxChars,
  );

  ctx.on('agent/pre-step', async ({ agent, signal }, next) => {
    const decision = await next();
    if (decision?.kind === 'reject' || signal?.aborted) return decision;
    if (!Array.isArray(decision?.messages)) return decision;
    if (agent) {
      const invoked = isSubjectManagerInvocation(decision.messages);
      const realUserPrompt = decision.messages.some(message => message?.source?.kind === 'user');
      if (invoked) {
        subjectToolRegistry.set(agent, [MANAGE_SUBJECTS_TOOL_NAME]);
        allowedSubjectAgents.add(agent);
      } else if (realUserPrompt) {
        subjectToolRegistry.set(agent, []);
        allowedSubjectAgents.delete(agent);
      }
    }
    // Only attach to steps admitting a real human prompt, not every tool step.
    if (!decision.messages.some(message => message?.source?.kind === 'user')) return decision;
    if (decision.messages.some(message => message?.source?.kind === 'pezmax-study-profile')) return decision;
    return {
      ...decision,
      messages: [...decision.messages, createStudyProfileMessage(reminderText)],
    };
  }, { prepend: true });
}
