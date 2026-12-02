import TwitchEvents, { type PlatformStamp } from "./Twitch";
import TwitchApiEvents from "./Twitch/commands";
import ChatCommandEvents from "./Chat/commands";
import CommandEvents from "./Command";
import ActionEvents from "./Action";
import ObsEvents from "./Obs";

export interface EventFactoryOpts {
  source: string;
}

export default class EventFactory {
  private source: string;

  constructor(opts?: EventFactoryOpts) {
    this.source = opts?.source ?? "unkown";
  }

  Twitch(stamp?: PlatformStamp) {
    return new TwitchEvents(this.source, stamp);
  }

  Action() {
    return new ActionEvents(this.source);
  }

  TwitchApi() {
    return new TwitchApiEvents();
  }

  ChatCommand() {
    return new ChatCommandEvents(this.source);
  }

  Command() {
    return new CommandEvents(this.source);
  }

  Obs() {
    return new ObsEvents(this.source);
  }
}
