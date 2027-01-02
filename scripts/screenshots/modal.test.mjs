import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import test from 'node:test';
import vm from 'node:vm';

const source = await readFile(path.resolve(import.meta.dirname, '../../src/internal/web/static/modal.js'), 'utf8');

function fixture() {
  const nodes = new Map(['manage-user-1', 'confirmation-modal', 'modal-backdrop', 'confirmation-title', 'confirmation-message'].map(id => [
    id, { id, style: { display: 'none' }, textContent: '' },
  ]));
  const document = { getElementById: id => nodes.get(id) ?? null, documentElement: { scrollTop: 0 } };
  const window = { pageYOffset: 0 };
  const context = vm.createContext({ document, window });
  vm.runInContext(source, context);
  let submissions = 0;
  const form = {
    getAttribute: name => ({ 'data-confirm-title': 'Log in as reader?', 'data-confirm': 'Changes affect the reader.' })[name],
    submit: () => submissions++,
  };
  return { context, nodes, document, form, submissions: () => submissions };
}

test('confirmation replaces the user modal instead of stacking over it', () => {
  const { context, nodes, form } = fixture();
  context.openModal('manage-user-1');
  context.confirmFormSubmission(form);
  assert.equal(nodes.get('manage-user-1').style.display, 'none');
  assert.equal(nodes.get('confirmation-modal').style.display, 'block');
  assert.equal(context.openModalId, 'confirmation-modal');
  assert.equal(nodes.get('confirmation-title').textContent, 'Log in as reader?');
});

test('canceling confirmation returns to the original user modal', () => {
  const { context, nodes, form, submissions } = fixture();
  context.openModal('manage-user-1');
  context.confirmFormSubmission(form);
  context.closeModal('confirmation-modal');
  assert.equal(nodes.get('confirmation-modal').style.display, 'none');
  assert.equal(nodes.get('manage-user-1').style.display, 'block');
  assert.equal(context.openModalId, 'manage-user-1');
  assert.equal(context.confirmedForm, null);
  assert.equal(submissions(), 0);
});

test('confirm submits once without reopening the original modal', () => {
  const { context, nodes, form, submissions } = fixture();
  context.openModal('manage-user-1');
  context.confirmFormSubmission(form);
  context.submitConfirmedForm();
  assert.equal(nodes.get('manage-user-1').style.display, 'none');
  assert.equal(nodes.get('confirmation-modal').style.display, 'none');
  assert.equal(context.openModalId, null);
  assert.equal(submissions(), 1);
});

test('backdrop cancellation restores the original modal', () => {
  const { context, nodes, document, form } = fixture();
  context.openModal('manage-user-1');
  context.confirmFormSubmission(form);
  document.onclick({ target: nodes.get('modal-backdrop') });
  assert.equal(nodes.get('confirmation-modal').style.display, 'none');
  assert.equal(nodes.get('manage-user-1').style.display, 'block');
});

test('confirmation outside a modal does not reopen an old user modal', () => {
  const { context, nodes, form } = fixture();
  context.openModal('manage-user-1');
  context.confirmFormSubmission(form);
  context.closeModal('confirmation-modal');
  context.closeModal('manage-user-1');
  context.confirmFormSubmission(form);
  context.closeModal('confirmation-modal');
  assert.equal(context.openModalId, null);
  assert.equal(nodes.get('manage-user-1').style.display, 'none');
});
