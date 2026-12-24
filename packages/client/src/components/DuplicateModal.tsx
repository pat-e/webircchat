import { answerDuplicatePrompt, useStore } from "../lib/store";
import { Btn, Modal } from "./ui";

const cancel = () => answerDuplicatePrompt(false);

export function DuplicateModal() {
  const prompt = useStore((s) => s.duplicatePrompts[0]);
  if (!prompt) return null;
  const { matches } = prompt;
  const first = matches[0];
  return (
    <Modal
      title="Already downloaded"
      onClose={cancel}
      footer={
        <>
          <Btn autoFocus onClick={cancel}>Cancel</Btn>
          <Btn kind="primary" onClick={() => answerDuplicatePrompt(true)}>Re-download anyway</Btn>
        </>
      }
    >
      <div className="break-words text-sm text-zinc-200">
        {matches.length === 1 ? (
          <p>
            <strong>{first.filename}</strong> was already downloaded and still exists at <code>{first.existingPath}</code>. Do you want to download it again?
          </p>
        ) : (
          <>
            <p>These downloads still exist on disk. Do you want to download them again?</p>
            <ul className="mt-3 list-disc space-y-1 pl-5">
              {matches.map(({ filename, existingPath }, i) => <li key={i} title={existingPath}>{filename}</li>)}
            </ul>
          </>
        )}
      </div>
    </Modal>
  );
}
