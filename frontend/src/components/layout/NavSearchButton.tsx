"use client";

import { IconSearch } from "@tabler/icons-react";
import { useSyncExternalStore, type MouseEventHandler } from "react";

const subscribe = () => () => {};
const clientReady = () => true;
const serverReady = () => false;

interface NavSearchButtonProps {
  className: string;
  title?: string;
  onClick?: MouseEventHandler<HTMLButtonElement>;
}

export default function NavSearchButton({
  className,
  title,
  onClick,
}: NavSearchButtonProps) {
  // Keep the server-rendered target disabled until React can handle the first click.
  const ready = useSyncExternalStore(subscribe, clientReady, serverReady);
  return (
    <button
      type="button"
      className={className}
      aria-label="搜索"
      title={title}
      disabled={!ready}
      onClick={onClick}
    >
      <IconSearch aria-hidden="true" stroke={1.8} />
    </button>
  );
}
