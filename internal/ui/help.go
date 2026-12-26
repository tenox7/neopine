package ui

// newHelp shows the help text of a screen.
func newHelp(screen, text string) *TextScreen {
	return newTextScreen("HELP FOR "+screen, text+helpFooter)
}

const helpFooter = `

---------------------------------------------------------------------------
NeoPine.  Keys are Pine's: the two bottom lines always show the
commands of the screen; O shows more.  Commands are not case sensitive.

  ? or ^G   help                 M   main menu         Q   quit
  L         folder list          I   message index     C   compose
  A         address book         S   setup             <   back
  ^L        redraw the screen
In the message index and the message text, S moves a message to a
folder, as V does (it is Pine's key for that).  Setup is M, S there.

The mouse: click a message or a folder to select it, click again (or
double-click) to open it, click a key in the menu to run it, scroll with
the wheel.  Right-click marks a message in the index.

Config: ~/.config/neopine/config.toml   Address book: ~/.addressbook
`

const helpGeneral = `GENERAL HELP

NeoPine is a mail program for the terminal in the spirit of Pine and Alpine.`

const helpMain = `HELP FOR THE MAIN MENU

The main menu leads to the other screens.  Choose a command with its
letter, with the arrow keys and Return, or with the mouse.

  ?  HELP             this text
  C  COMPOSE MESSAGE  write a new message
  I  MESSAGE INDEX    the messages in the current folder
  L  FOLDER LIST      every folder of every account
  F  SEARCH           find messages in all folders
  A  ADDRESS BOOK     nicknames for addresses
  B  BACKUP           copy all mail into files
  S  SETUP            options, accounts, colors, signature
  Q  QUIT             leave NeoPine
  G  GOTO FOLDER      open a folder by name (Tab completes)

NeoPine opens the INBOX of the first account when it starts; the title bar
shows the open folder.  The lines below the menu show each account and
whether it is connected.

"Spell check is off" at the bottom: the composer cannot mark misspelled
words.  It uses the spell checker of this computer, aspell (or
hunspell), and found none: install one.  Or the checker failed: the
line says why.  Setup, C: spell-check = false takes the line away.`

const helpBackup = `HELP FOR BACKUP

BACKUP copies all mail of all accounts into files on this computer.

  B  BACKUP    get the mail the backup does not have yet
  A  READ ALL  read every message again and add what the backup lacks
  V  VERIFY    read every copy in the backup and compare it (no network)
  D  FOLDER    where the backup is (backup_dir)
  F  FORMAT    the format of a new backup (backup_format)
  ^C STOP      stop the backup that runs; the next one goes on from there

A backup first counts the mail of all folders.  Then it shows a bar,
the speed and the time that is left, from the speed so far.

You can leave this screen while a backup runs.

What a backup is:

  - One directory for each account, one mailbox for each folder.
  - The first run copies all mail.  The next runs copy only new mail.
  - A backup only grows.  Mail you delete or move later stays in it.
    A folder you rename is a new folder for the backup.
  - Nothing is changed on the server: the backup only reads.
  - A run that stops (^C, quit, a lost connection) loses nothing.  Start
    it again and it goes on.
  - There is no restore.  The copies are plain mail files: open them with
    a mail program, or add the folder as a local account.

Formats (a backup keeps the format it was made with):

  eml      one .eml file for each message, every byte kept.  Any mail
           program opens them.  The file names tell the date and the
           subject.  The default.
  maildir  one file for each message, every byte kept: mutt, Dovecot.
  mbox     one file for each folder: Pine, Thunderbird, Apple Mail.
           Line ends become LF, and a line that starts with "From " gets
           a ">".  A program that copies files (Time Machine) copies the
           whole file again after each new message.
  mmdf, mbx, mtx, tenex, mh, mx, mix
           Pine's other formats.

From the command line (for cron):  neopine backup [options] [folder]
"neopine backup -h" lists the options.`

const helpIndex = `HELP FOR THE MESSAGE INDEX

One line per message:

  X+N* 12 Dec  8 Ada Lovelace    (12K) Subject

  X  the message is marked (: or right-click marks; ; marks by a word)
  +  the message is addressed to you
  N  new (unseen)     D  deleted     A  answered     F  forwarded
  *  flagged as important
  @ (or a paper clip) before the subject: the message has attachments

Moving:   arrows, P/N, - and Space page, Home/End, Tab next new message
Viewing:  Return or > opens; a double click opens
Acting:   D delete (moves to Trash; see Setup > Accounts > F)
          U undo the last D, V or !; on a message marked D: undelete.
            Just after ^X: U takes the message back (it is not sent)
          X expunge (asks, then removes marked mail for good)
          R reply     F forward     V move to another folder (also S)
          ! report spam: the mail goes to the Junk folder
          * flag      E export to a file    | pipe to a command
          ^T mark as unread; on an unread message: as read (also Alt+U)
          T take the sender's address into the address book
          @ compose to: a new, empty message to the sender
            (to the To line of your own mail, as in Sent)
          W search (headers here, then the server)    $ sort
          / filter: show only the messages that have a text
          H collapse or expand a thread (sort by thread: $, then T)
          G go to another folder      ^R check for new mail now

When messages are marked, D, U, V, !, * and ^T work on all of them.

D, V and ! take the mail out of the list at once.  The server moves it
60 seconds after your last D, V, ! or U (undo-seconds in Setup > Config;
0 = at once).  Until then U brings the last ones back.  The status line
tells how many messages wait.  They also move when you open another
folder, press X, or quit.

Filter:  / asks for a text.  While you type, the index shows only the
messages with that text in the sender, the recipients or the subject.
Return keeps the filter and also asks the server, which looks in the
text of the messages too.  / again changes the filter.  Esc, or a
filter with no text, shows all messages again.  The commands work on
the messages the index shows.

Threads:  $, then T sorts by thread.  A reply is under the message it
answers, with the lines of a tree before its subject.  A reply to a
message that is not in the folder goes under the oldest message with the
same subject.  The thread with the newest mail is last.  H collapses the
thread under the cursor to one line, "[+3] Subject" (N: it hides unread
mail), and expands it again.  The commands work on the lines you see: on
a collapsed thread only on its first message, and X does not expunge the
replies it hides.

Spam:  ! marks the mail as junk for the server ($Junk) and moves it to
the Junk folder.  A server can learn from that; which servers do is
their own matter.  In the Junk folder ! is the reverse: the mail is
marked as not junk and goes to INBOX.

Headers load as you scroll, so very large folders open at once.
New mail is noticed at once (IMAP IDLE) or every check-interval seconds.
In a Drafts folder, Return resumes the composition.

Panes: three keys change what the index shows (O, OTHER CMDS shows
them).  NeoPine keeps the choice.

  =  Preview on and off: the text of the selected message.
  ~  Layout: the preview below the list, or at its right.
  \  Folder pane on and off: the folders in a column at the left.

    folders | messages          folders | messages | preview
            |----------                 |          |
            | preview                   |          |

  [  ]  Open the folder before, the next folder (the order of the
        folder list).  The folder pane need not be on the screen.

Sizes: the mouse moves the lines between the panes.  Press the button
  on a line, move the mouse, let the button go.  NeoPine keeps the size.
  Two quick clicks on a line give back the size NeoPine chooses.

Name column: ( makes the column of the sender's name narrower, )
  wider.  The mouse does it too: press the button on the size of a
  message, "(12K)", between the name and the subject, move the mouse,
  let the button go.  NeoPine keeps the size.
  Setup > Config: name-width is the number of columns; 0 is the size
  NeoPine chooses (at most 20 columns: the subject gets the rest).

Preview:
  Space and - page the text of the preview.  Space at its end goes to
  the next message.  PgDn and PgUp page the list.
  The mouse wheel over the list moves the selected line; over the
  preview it scrolls the text.  A click on a link opens it.
  The preview is the text: Return opens the message with its header
  and its attachments.
  A message that stays in the preview for 2 seconds is marked as read,
  and the pictures in its text show then.  A message the cursor only
  passes loads no picture from the web (a load tells the sender that
  you read the mail).
  The bar above the text looks as the title bar.  Setup, Kolor gives it
  other colors (Preview: bar above text).
  At the right of the list, a message takes two lines of the list: the
  sender and the date, then the subject.

Folder pane:
  < or Left   the keys go to the folders (the bar moves there)
  P, N        the folder before, the next folder
  Return, >   open the folder; the keys go back to the messages
  Tab         back to the messages, no folder opens
  <           again: the folder list (add, rename, delete a folder)
  A click on a folder opens it.  The number is its new mail.
  The commands for messages (D, R, F...) do nothing in the folder pane.

  A small screen shows less: no folder pane under 47 columns, the
  preview below when there is no room at the right.
  A screen with fewer than 10 lines for the index has no preview.`

const helpViewer = `HELP FOR THE MESSAGE TEXT

Moving:   arrows scroll, Space and - page, Home/End, the mouse wheel
          N and P go to the next and previous message
Acting:   R reply   F forward   D delete   V move (also S)   * flag
          ! report spam (to Junk; in the Junk folder: not spam, to INBOX)
          U undo the last D, V or ! (it shows the message again), or
            take back the message you just sent (^X)
          E export  | pipe      T take address      W search the text
          @ compose to: a new, empty message to the sender
            (to the To line of your own mail, as in Sent)
          ^T mark as unread (^T again: as read).  It stays unread until
          you open it again.
Parts:    > lists the attachments: view, save, pipe, open
Headers:  H shows every header line, H again the short form
Links:    Tab and Shift+Tab select links, Return opens the selected one;
          a click opens a link.  mailto: links start the composer.
          In HTML mail the underlined text is the link, and a link the
          mail draws as a button is a button.  Tab shows where a link
          goes.  "name.com [-> other.net]": the text names one site,
          the link opens another.  The terminal gets the links too
          (OSC 8), so its own way to open or copy a link works.
          A long web address shows its site and 20 characters more,
          then "...".  The link opens whole.  Setup > Config:
          link-length is the number of characters, 0 = whole addresses.
          Web links open with the "browser" command in Setup > Config
          (default: open on macOS, xdg-open on Linux).
Pictures: the pictures of an HTML message show in the text: the real
          pictures in kitty and Ghostty, coarse ones made of colored
          blocks in other terminals.
          One pixel of a picture is one pixel of the screen: sharp,
          and small on a screen with many pixels.  ] makes the
          pictures larger, [ smaller.  Setup > Config: image-zoom
          is the size at the start, in percent.
          Pictures on the web load when
          you open the message: a load tells the sender that you read
          the mail.  Setup > Config: web-images = ask loads them only
          when you press Y, never loads none.  Y tries again the
          pictures that did not load.
          A plain text message can name a picture on the web as
          ![](https://...): it shows too, in place of that line.

Lists:    a message of a mailing list has the line "[ Mailing list:
          Z unsubscribes ]" under its header.  Z, or a click on the
          line, asks first and tells what goes where: a web request
          to the sender, a mail from you to the list, or the page of
          the list in the browser.  Use it for newsletters.  Do not
          use it for spam: it tells the sender that your address works.

PGP:      a signed or encrypted message has a line under its header
          that tells what gpg found: a good signature and who signed,
          a BAD signature (the text was changed), a key that is not in
          your keyring.  An encrypted message is decrypted when it
          opens; when your key needs its passphrase, gpg gets the
          terminal and asks.  A click on the line tries again.

Invites:  a message with an invitation (calendar data) shows a box
          under its header: what, when (in your own time), where, who.
          > and Return on its part, or a click on the line under the
          box, ask Accept, Maybe or Decline.  The answer goes as a
          mail to the organizer, with a copy in Sent.  NeoPine has no
          calendar of its own: put the event in yours (S saves the
          .ics file in the attachment list).

Outlook:  the files in a winmail.dat (the form in which Outlook and
          Exchange can send a message) show as attachments of their
          own.  A winmail.dat with no files stays as it is: Return on
          it in the attachment list shows its text.

HTML-only messages are shown as text, with the links numbered at the
end.  Choose prefer-html in Setup Config to see the HTML part of messages
that have both.

Display filters (in config.toml) can transform the text, for example to
decrypt PGP messages.`

const helpAttach = `HELP FOR THE ATTACHMENT INDEX

Every part of the message.  Return views the selected one:

  text      in the pager
  HTML      as text
  a message (a forwarded message, a .eml file) in the message view, as
            a message of a folder: its text, pictures, links and its
            own attachments.  There R replies, F forwards, E saves it
            as a file and V copies it to a folder.  < goes back.
  images    in the terminal, with sixel (xterm -ti vt340, foot, WezTerm,
            mlterm, a real VT340), kitty graphics (kitty, Ghostty) or
            iTerm2 inline images; else with the image viewer
  others    with the system's opener (open, xdg-open)

  S  save to a file     O  open with a program you type     | pipe

Setup > Config: images = external opens every image outside the
terminal; image-viewer sets the program, e.g. open -a Preview.`

const helpText = `HELP FOR THE TEXT VIEWER

Arrows scroll, Space and - page, W searches, < goes back.`

const helpFolders = `HELP FOR THE FOLDER LIST

Every account is a folder collection.  The counts show new and total
messages where the server tells them.

  Return or >  open the folder       A  add a folder
  D            delete a folder       R  rename a folder
  W            find a folder         ^R refresh the list and counts
  Z            count the sizes of all folders (Z again stops it)
  F            search the messages of all folders

Sizes (KB, MB, GB) show at the right when the account has them at hand:
mail in files, and an IMAP server that tells the size of a folder.
Another IMAP server must tell the size of every message: that is the
Z key.  It can take long in a large folder; the mail does not wait for
it.  The sizes of Z are from the time of the count.

The Total row under the folders of an account has the sums: folders,
messages, size.  The messages show when every folder has a count.  When
only some folders have a size, the row says how many.  With more than
one account, the list ends with the sums of all accounts.

A click selects a folder, a second click or a double click opens it.`

const helpSearch = `HELP FOR SEARCH

F (in the main menu and the folder list) searches every folder of every
account for a text: in the sender, the recipients, the subject and the
text of the messages.  / in the message index is not this: it filters
the open folder only.

The list shows what is found while the search goes on, the newest
first: date, folder, sender, subject.

  Return or >  open the message in its folder
  P N          previous and next message
  - Spc        previous and next page
  F            search again, for another text
  <            leave the list (a search that runs stops)

A message opens in its own folder: all commands work there as in the
index (D, V, R ...).  < in the message comes back to this list.

The search only reads.  An IMAP account is searched on a connection of
its own, so the open folder does not wait.  An account that is not
online is not searched.  The list has the newest 500 messages of each
folder; the line at the top says when there are more.  Gmail's All Mail
and Starred have the mail of the other folders again: a message there
shows only when no other folder has it.`

const helpCompose = `HELP FOR THE COMPOSER

The header:  Tab or Return goes to the next field, the arrows move.
  To, Cc, Bcc   addresses separated by commas.  Address book nicknames
                are expanded; Tab completes a nickname or name.
  ^T            choose addresses from the address book
  ^R            rich headers: shows From and Bcc
  ^J            attach a file (Tab completes the path); in the Attchmnt
                field ^K removes the last attachment
  Drop a file   on the terminal window: NeoPine asks, then attaches it.
                The terminal pastes the path of the file, so N at the
                question puts that path into the text.  No question in
                the Attchmnt field and after ^J.  On another screen a
                dropped file starts a new message.

The text is a small pico.  It wraps as you type at the fill column.
Auto justify: the paragraph you write in is laid out again at each
  change, as in a word processor.  A word that does not fit goes to the
  next line, and the lines after it follow; text you remove pulls
  words back up.  Only the line ends that NeoPine made are moved.  A
  line you ended with Return stays a line of its own, so paragraphs,
  lists and the signature are never joined.  Quoted text and pasted
  lines do not change until you write in them.  ^J justifies a
  paragraph that does not flow (to the next empty line); it flows from
  then on.  Setup, C: auto-justify turns it off.
  ^A ^E    start, end of line        ^Y ^V    previous, next page
  ^K       cut the line (repeat to cut more)   ^U   paste what was cut
  ^J       justify the paragraph     ^W       search
  ^R       insert a file             ^T       correct the spelling
  ^_       edit the text in your editor ($VISUAL, $EDITOR)

Spelling: a word the spell checker does not know is marked while you
  write.  Nothing is pressed for it.  NeoPine uses the checker of this
  computer: aspell, or hunspell.  With none, no word is marked, and
  the main menu says so.
  Quoted text, the signature and a forwarded message are not checked.
  ^T opens the checker itself: it goes from word to word, proposes
  corrections and can add a word to your own word list.
  Setup, C: spell-check turns the marks off, spell-lang is the
  dictionary.  Setup, K has the color (Composer: misspelled words).

  ^X  send     ^O  postpone (to the Drafts folder)     ^C  cancel

PGP: when gpg is installed, the send question has G (sign) and E
  (encrypt).  NeoPine uses your keys in gpg's keyring and never asks the
  network for a key.  E encrypts to every recipient and to you, so you
  can read the copy in Sent; it needs a key of each recipient.  A Bcc
  recipient is not named in the encrypted message.  When your key needs
  its passphrase, gpg gets the terminal and asks.  The subject is not
  encrypted, and a postponed message is saved as you wrote it.  An
  answer to an encrypted message is encrypted too.  Setup, C: pgp,
  pgp-sign (sign every message), gpg-program.

Attachment reminder: when your text says "attached" (or a word like it
  in another language) and the message has no file, ^X asks first, and
  the answer is n unless you press y.  Quoted text and the signature do
  not count.  Setup, C: attach-reminder, attach-words.

Undo send: after ^X the composer closes, and the message waits 10
  seconds before it goes (undo-send-seconds in Setup > Config; 0 = at
  once).  The status line counts the seconds.  Until then U takes it
  back: the message opens again as it was.  Quit sends it at once.  A
  send that fails opens the message again.

A copy of sent mail goes to the Sent folder (not for Gmail, which keeps
its own).  Send filters in config.toml can sign or encrypt the text.`

const helpAddrBook = `HELP FOR THE ADDRESS BOOK

The address book is ~/.addressbook in Pine's format, so an existing Pine
or Alpine address book works as it is.

  A  add an entry      Return or E  change it      D  delete it
  C  compose to it     W  search                   < back

An entry with more than one address is a distribution list.  From the
composer (^T), Return or S puts the entry in the field.`

const helpSetup = `HELP FOR SETUP

  C  Config       general options; Return changes the selected one
  A  Accounts     add (Gmail, Outlook, IMAP, Fastmail, iCloud, local
                  Unix mail, Maildir, an Outlook .pst file),
                  sign in with the browser, sign out, remove
  K  Kolor        the colors of each thing on the screen, and the look:
                  modern (colors and emoji), alpine (the classic
                  reverse-video look), vt (real DEC terminals: ASCII and
                  DEC line drawing, no colors, 7-bit)
  S  Signature    edit ~/.signature
  F  Config file  edit config.toml: display filters, send filters, hooks
                  and key-bound commands live there

Options are saved at once in ~/.config/neopine/config.toml.`

const helpKolor = `HELP FOR SETUP KOLOR

The first line is the look: modern (colors and emoji), alpine (the
classic reverse-video look) or vt (real DEC terminals).  Return or L
changes it.

Each other line is a thing on the screen, shown in its colors: the title
bar, the key menu, the selected line, new mail in the index, header
names, quoted text, links...

  Return, C  change the selected line: the look, or the colors
  D          give the line the colors of the look again
  R          give all lines the colors of the look again (it asks)
  L          the look: modern, alpine, vt, emoji on or off
  E          back to Setup

To change a line, choose its text color in the left list and its
background in the right list (Tab goes from one list to the other,
Return selects).  The sample at the top shows the result at once.

  as the look has it        no color of your own
  the terminal's own color  the color your terminal uses for text, or
                            for its background
  orange ... pure-white     the colors of the modern look, with the
                            thing that has each one.  So a thing can
                            get the color of another thing: the orange
                            of the status line, the blue of the title.
  black ... bright-white    the 16 colors every color terminal has.
                            The terminal decides how they look.
  other                     a number from 0 to 255 (the terminal's 256
                            colors), or #rrggbb (as #ff8800: red, green,
                            blue in hex)

The colors show in the modern look.  The alpine and vt looks have no
colors: they use reverse video and bold, as a terminal of 1990.

Changes are saved at once, in the [theme] table of config.toml:
title_fg, title_bg, select_bg, quote1_fg...  You can edit them there
too (Setup, F).`

const helpAccounts = `HELP FOR ACCOUNTS

  A  add an account: a wizard (one question at a time), or a full form
     with every setting. Both find the servers from the email address
  Return  change the account: the full form
  F  folder roles: which folders are Sent, Drafts, Trash, Archive, Junk,
     and what D (delete) does
  L  sign in with the browser (OAuth2: Gmail, Microsoft 365)
  O  sign out (forget the token or the saved password)
  C  connect again
  D  remove the account from the config
  V  show its folders

Finding servers: known providers, the domain's autoconfig, Thunderbird's
ISP database (this sends the domain name to thunderbird.net), MX and
DNS SRV records, then a guess.

Gmail and Microsoft 365: L opens the browser, you sign in there.
If this NeoPine has no OAuth client built in, the wizard shows how to make
one (once, about 10 minutes).  Or use an app password.

Passwords: NeoPine asks once, then keeps the password in the system keychain
(set keyring = false to stop that). Or set password_cmd in the config.

Local (Unix mail, as Pine): INBOX is the system mailbox (/var/mail/USER
or $MAIL). The other folders are the files in ~/mail, in any format
Pine knows: mbox, MMDF, MBX, MIX, MH, MX, Tenex, MTX, and maildir.
New folders are mbox (folder_format changes that). Mail goes out with
sendmail, or an SMTP server.  A folder name that starts with / or ~ is
that file, e.g. G ~/mbox.

Message file (.eml): "neopine FILE.eml" shows the message; with more
files, the index lists them.  NeoPine only reads the files.  V copies a
message to a folder of your first account; R and F write with it.

Outlook data file (.pst or .ost): the account type is pst, and path is
the file.  NeoPine only reads the file and never changes it: D, X and
the folder commands do nothing there, and a mark (read, flagged) lasts
until you quit.  V copies messages to a folder of the first account
that takes mail.  "neopine FILE.pst" opens a file for one run, with no
account set up.  B (Backup) writes its mail into files, as the mail of
every account.  A password on the file is not asked for: Outlook does
not encrypt the mail with it.`

const helpOAuthGuide = `HELP FOR SIGN-IN SETUP

Google and Microsoft let a mail program sign in only with an OAuth
client: an app ID that they give to the program.  Thunderbird has one
from Mozilla.  This NeoPine was built without one, so you make your own.
You do it once.  Nobody else sees it.

  1-9  open the page of a step in the browser
       (no browser, e.g. on a VT100: type the address on another computer)
  C    paste the client ID (and the secret), then go on
  <    cancel

Google: the app is not verified, so at sign-in Google says "Google
hasn't verified this app".  Push Advanced, then "Go to NeoPine".
At most 100 different Google accounts can ever sign in with one
client.  For you alone that is no limit.

To build NeoPine with the client inside, so that nobody needs these steps,
see docs/oauth.md.`

const helpRoles = `HELP FOR FOLDER ROLES

NeoPine needs to know which folders hold sent mail, drafts and deleted mail.
It starts with what the server says (SPECIAL-USE), else it guesses from
the folder names. Check each line.

  Return  pick the folder         +  create a folder
  -       no folder (Archive, Junk only)
  T       what D (delete) does    A  save
  ^C      not now (NeoPine asks again next time)

What D does:
  Move to Trash   the default. In Trash, D only marks; X removes for good.
  Mark only       like Pine: D marks, X removes for good.
  Remove          D removes for good at once, after a question.

X always asks first and removes only the messages you see marked.

Safety when mail is removed for good (X, Remove, delete folder):
  - More than confirm-count messages (20): you type the count.
  - A copy goes to removed/ACCOUNT/FOLDER-DATE.mbox in the NeoPine data
    folder (~/.local/share/neopine) for keep-removed-days (30). Open it
    with G in a local account, or in any mail program. removed.log lists
    what was removed.
  - Quit removes nothing, unless Setup says so: expunge-on-quit (only what
    you marked in this session, never Trash), empty-trash-on-quit.
  - Gmail removes mail marked deleted at once: there D asks first.
  - trash_folder = "local:Trash" keeps deleted mail in ~/mail/Trash of the
    local account, not on the server.`

const helpAccountForm = `HELP FOR THE ACCOUNT FORM

Every setting of the account, as in config.toml. Lines that do not apply
to the account type are hidden.

  Return or C  change the line (choices go round; text opens a prompt)
  D            clear the line (back to the default)
  F            find the servers from the email address
  S            save, then connect
  E            leave (asks when something changed)

Finding servers: known providers, the domain's autoconfig file,
Thunderbird's ISP database (this sends the domain name to
thunderbird.net), MX records, DNS SRV records, then a guess.

Empty folder lines are fine: after connecting, NeoPine asks you to confirm
the folders, with what the server says.

oauth_client_id shows only when this NeoPine has no OAuth client built in.
Return on it, while empty, shows how to make one.`
