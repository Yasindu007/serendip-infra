// Every test starts like a freshly opened console: nothing shared, nothing lost.
import { beforeEach } from "vitest";
import { setConnectionLost } from "./api/connection";
import { forgetShared } from "./api/shared";

beforeEach(() => {
  forgetShared();
  setConnectionLost(false);
});
